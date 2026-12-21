package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	formsapi "google.golang.org/api/forms/v1"
	gapi "google.golang.org/api/googleapi"

	"github.com/rin2yh/terraform-provider-googleforms/internal/drive"
	"github.com/rin2yh/terraform-provider-googleforms/internal/forms"
)

// fakeFormsAPI is an in-memory Forms and Drive API holding one form. It applies
// batchUpdate requests to the form and records every call.
type fakeFormsAPI struct {
	form     *formsapi.Form
	loc      drive.FileLocation
	revision int
	nextID   int
	calls    []string
	batches  []*formsapi.BatchUpdateFormRequest
	// editBeforeBatch simulates someone editing the form between GetForm and
	// BatchUpdate.
	editBeforeBatch bool
	// locErr, moveErr, renameErr and publishErr make GetFileLocation,
	// MoveFile, RenameFile and SetPublishSettings fail.
	locErr     error
	moveErr    error
	renameErr  error
	publishErr error
}

var (
	_ forms.API = (*fakeFormsAPI)(nil)
	_ drive.API = (*fakeFormsAPI)(nil)
)

func (f *fakeFormsAPI) revisionID() string { return fmt.Sprintf("rev-%d", f.revision) }

func (f *fakeFormsAPI) GetForm(_ context.Context, formID string) (*formsapi.Form, error) {
	f.calls = append(f.calls, "GetForm")
	if formID != f.form.FormId {
		return nil, fmt.Errorf("unexpected form %q", formID)
	}
	b, err := json.Marshal(f.form)
	if err != nil {
		return nil, err
	}
	var out formsapi.Form
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	out.RevisionId = f.revisionID()
	return &out, nil
}

func (f *fakeFormsAPI) CreateForm(context.Context, string, string) (*formsapi.Form, error) {
	return nil, errors.New("CreateForm must not be called")
}

func (f *fakeFormsAPI) TrashFile(context.Context, string) error {
	return errors.New("TrashFile must not be called")
}

func (f *fakeFormsAPI) BatchUpdate(_ context.Context, _ string, req *formsapi.BatchUpdateFormRequest) (*formsapi.BatchUpdateFormResponse, error) {
	f.calls = append(f.calls, "BatchUpdate")
	f.batches = append(f.batches, req)
	if f.editBeforeBatch {
		f.revision++
	}
	if req.WriteControl == nil || req.WriteControl.RequiredRevisionId != f.revisionID() {
		return nil, errors.New("revision mismatch")
	}
	for _, r := range req.Requests {
		if err := f.apply(r); err != nil {
			return nil, err
		}
	}
	f.revision++
	return &formsapi.BatchUpdateFormResponse{}, nil
}

func (f *fakeFormsAPI) apply(r *formsapi.Request) error {
	items := f.form.Items
	switch {
	case r.UpdateFormInfo != nil:
		for m := range strings.SplitSeq(r.UpdateFormInfo.UpdateMask, ",") {
			switch m {
			case "title":
				f.form.Info.Title = r.UpdateFormInfo.Info.Title
			case "description":
				f.form.Info.Description = r.UpdateFormInfo.Info.Description
			}
		}
	case r.UpdateSettings != nil:
		f.form.Settings = &formsapi.FormSettings{EmailCollectionType: r.UpdateSettings.Settings.EmailCollectionType}
	case r.DeleteItem != nil:
		i := int(r.DeleteItem.Location.Index)
		f.form.Items = slices.Delete(items, i, i+1)
	case r.CreateItem != nil:
		f.nextID++
		it := *r.CreateItem.Item
		it.ItemId = fmt.Sprintf("new-item-%d", f.nextID)
		if it.QuestionItem != nil {
			q := *it.QuestionItem.Question
			q.QuestionId = fmt.Sprintf("new-q-%d", f.nextID)
			it.QuestionItem = &formsapi.QuestionItem{Question: &q}
		}
		f.form.Items = slices.Insert(items, int(r.CreateItem.Location.Index), &it)
	case r.MoveItem != nil:
		from, to := int(r.MoveItem.OriginalLocation.Index), int(r.MoveItem.NewLocation.Index)
		it := items[from]
		items = slices.Delete(items, from, from+1)
		f.form.Items = slices.Insert(items, to, it)
	case r.UpdateItem != nil:
		i := int(r.UpdateItem.Location.Index)
		if items[i].ItemId != r.UpdateItem.Item.ItemId {
			return fmt.Errorf("updateItem at %d: item ID %q, want %q", i, r.UpdateItem.Item.ItemId, items[i].ItemId)
		}
		items[i] = r.UpdateItem.Item
	default:
		return errors.New("empty request")
	}
	return nil
}

func (f *fakeFormsAPI) SetPublishSettings(_ context.Context, _ string, published, accepting bool) error {
	f.calls = append(f.calls, fmt.Sprintf("SetPublishSettings(%t,%t)", published, accepting))
	if f.publishErr != nil {
		return f.publishErr
	}
	f.form.PublishSettings = &formsapi.PublishSettings{PublishState: &formsapi.PublishState{
		IsPublished: published, IsAcceptingResponses: accepting,
	}}
	return nil
}

func (f *fakeFormsAPI) GetFileLocation(context.Context, string) (drive.FileLocation, error) {
	f.calls = append(f.calls, "GetFileLocation")
	if f.locErr != nil {
		return drive.FileLocation{}, f.locErr
	}
	return f.loc, nil
}

func (f *fakeFormsAPI) MoveFile(_ context.Context, _, from, to string) error {
	f.calls = append(f.calls, fmt.Sprintf("MoveFile(%s->%s)", from, to))
	if f.moveErr != nil {
		return f.moveErr
	}
	if from != f.loc.ParentID {
		return fmt.Errorf("move from %q, but the form is in %q", from, f.loc.ParentID)
	}
	f.loc.ParentID = to
	return nil
}

func (f *fakeFormsAPI) RenameFile(_ context.Context, _, name string) error {
	f.calls = append(f.calls, fmt.Sprintf("RenameFile(%s)", name))
	if f.renameErr != nil {
		return f.renameErr
	}
	f.form.Info.DocumentTitle = name
	// Renaming the Drive file may advance the form's revision.
	f.revision++
	return nil
}

func resourceSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewFormResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Schema: %v", resp.Diagnostics)
	}
	return resp.Schema
}

func tfItem(key, typ, title, itemID, questionID string, opts ...string) formItemModel {
	o := types.ListNull(types.StringType)
	if opts != nil {
		var elems []attr.Value
		for _, v := range opts {
			elems = append(elems, types.StringValue(v))
		}
		o = types.ListValueMust(types.StringType, elems)
	}
	return formItemModel{
		Key:         types.StringValue(key),
		Type:        types.StringValue(typ),
		Title:       types.StringValue(title),
		Description: types.StringValue(""),
		Required:    types.BoolValue(false),
		Options:     o,
		ItemID:      stringOrNull(itemID),
		QuestionID:  stringOrNull(questionID),
	}
}

func tfForm(t *testing.T, title, folder string, published, accepting bool, items ...formItemModel) formResourceModel {
	t.Helper()
	list, diags := types.ListValueFrom(context.Background(), itemObjectType(), items)
	if diags.HasError() {
		t.Fatalf("items: %v", diags)
	}
	return formResourceModel{
		ID:                  types.StringValue("form-1"),
		Title:               types.StringValue(title),
		DocumentTitle:       types.StringValue("doc"),
		Description:         types.StringValue(""),
		EmailCollectionType: types.StringValue(emailDoNotCollect),
		Published:           types.BoolValue(published),
		AcceptingResponses:  types.BoolValue(accepting),
		FolderID:            stringOrNull(folder),
		DriveID:             types.StringNull(),
		ResponderURI:        types.StringValue("https://example.com/r"),
		EditURI:             types.StringValue(editURI("form-1")),
		Items:               list,
	}
}

func toState(t *testing.T, s schema.Schema, m *formResourceModel) tfsdk.State {
	t.Helper()
	st := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)}
	if m != nil {
		if diags := st.Set(context.Background(), m); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
	}
	return st
}

func toPlan(t *testing.T, s schema.Schema, m *formResourceModel) tfsdk.Plan {
	t.Helper()
	st := toState(t, s, m)
	return tfsdk.Plan{Schema: s, Raw: st.Raw}
}

func items(t *testing.T, m formResourceModel) []formItemModel {
	t.Helper()
	got, diags := m.itemModels(context.Background())
	if diags.HasError() {
		t.Fatalf("items: %v", diags)
	}
	return got
}

// remoteForm is the API form that matches baseState.
func remoteForm() *formsapi.Form {
	text := func(id string) *formsapi.QuestionItem {
		return &formsapi.QuestionItem{Question: &formsapi.Question{QuestionId: id, TextQuestion: &formsapi.TextQuestion{}}}
	}
	return &formsapi.Form{
		FormId:       "form-1",
		ResponderUri: "https://example.com/r",
		Info:         &formsapi.Info{Title: "T", DocumentTitle: "doc"},
		Settings:     &formsapi.FormSettings{EmailCollectionType: emailDoNotCollect},
		PublishSettings: &formsapi.PublishSettings{PublishState: &formsapi.PublishState{
			IsPublished: true, IsAcceptingResponses: true,
		}},
		Items: []*formsapi.Item{
			{ItemId: "item-a", Title: "A", QuestionItem: text("q-a")},
			{ItemId: "item-b", Title: "B", QuestionItem: &formsapi.QuestionItem{Question: &formsapi.Question{
				QuestionId: "q-b",
				ChoiceQuestion: &formsapi.ChoiceQuestion{Type: "RADIO", Options: []*formsapi.Option{
					{Value: "x"}, {Value: "y"},
				}},
			}}},
			{ItemId: "item-s", Title: "S", PageBreakItem: &formsapi.PageBreakItem{}},
		},
	}
}

func baseState(t *testing.T) formResourceModel {
	return tfForm(t, "T", "folder-1", true, true,
		tfItem("a", "short_answer", "A", "item-a", "q-a"),
		tfItem("b", "radio", "B", "item-b", "q-b", "x", "y"),
		tfItem("s", "section", "S", "item-s", ""),
	)
}

func runUpdate(t *testing.T, api *fakeFormsAPI, state, plan formResourceModel) (formResourceModel, resource.UpdateResponse) {
	t.Helper()
	ctx := context.Background()
	s := resourceSchema(t)
	r := &formResource{forms: api, drive: api}
	req := resource.UpdateRequest{State: toState(t, s, &state), Plan: toPlan(t, s, &plan)}
	resp := resource.UpdateResponse{State: tfsdk.State{Schema: s, Raw: req.Plan.Raw}}
	r.Update(ctx, req, &resp)
	var got formResourceModel
	if !resp.Diagnostics.HasError() {
		if diags := resp.State.Get(ctx, &got); diags.HasError() {
			t.Fatalf("state: %v", diags)
		}
	}
	return got, resp
}

func TestUpdateAppliesChanges(t *testing.T) {
	api := &fakeFormsAPI{form: remoteForm(), loc: drive.FileLocation{ParentID: "folder-1"}, revision: 7}
	state := baseState(t)
	plan := tfForm(t, "T2", "folder-2", true, false,
		tfItem("b", "radio", "B", "item-b", "q-b", "x", "y", "z"),
		tfItem("c", "paragraph", "C", "", ""),
		tfItem("a", "short_answer", "A2", "item-a", "q-a"),
	)
	plan.DriveID = types.StringUnknown()
	planItems := items(t, plan)
	planItems[1].ItemID, planItems[1].QuestionID = types.StringUnknown(), types.StringUnknown()
	list, _ := types.ListValueFrom(context.Background(), itemObjectType(), planItems)
	plan.Items = list

	got, resp := runUpdate(t, api, state, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}

	wantCalls := []string{
		"GetForm", "BatchUpdate",
		"GetFileLocation", "MoveFile(folder-1->folder-2)",
		"SetPublishSettings(true,false)",
		"GetForm", "GetFileLocation",
	}
	if d := cmp.Diff(wantCalls, api.calls); d != "" {
		t.Errorf("calls (-want +got):\n%s", d)
	}
	if len(api.batches) != 1 {
		t.Fatalf("batchUpdate calls = %d, want 1", len(api.batches))
	}
	if got := api.batches[0].WriteControl.RequiredRevisionId; got != "rev-7" {
		t.Errorf("requiredRevisionId = %q, want rev-7", got)
	}

	if got.Title.ValueString() != "T2" || got.FolderID.ValueString() != "folder-2" ||
		!got.Published.ValueBool() || got.AcceptingResponses.ValueBool() {
		t.Errorf("state title=%s folder=%s published=%s accepting=%s",
			got.Title, got.FolderID, got.Published, got.AcceptingResponses)
	}
	type row struct{ Key, Type, Title, ItemID, QuestionID string }
	var rows []row
	for _, it := range items(t, got) {
		rows = append(rows, row{it.Key.ValueString(), it.Type.ValueString(), it.Title.ValueString(), it.ItemID.ValueString(), it.QuestionID.ValueString()})
	}
	wantRows := []row{
		{"b", "radio", "B", "item-b", "q-b"},
		{"c", "paragraph", "C", "new-item-1", "new-q-1"},
		{"a", "short_answer", "A2", "item-a", "q-a"},
	}
	if d := cmp.Diff(wantRows, rows); d != "" {
		t.Errorf("items (-want +got):\n%s", d)
	}
	var opts []string
	if diags := items(t, got)[0].Options.ElementsAs(context.Background(), &opts, false); diags.HasError() {
		t.Fatalf("options: %v", diags)
	}
	if d := cmp.Diff([]string{"x", "y", "z"}, opts); d != "" {
		t.Errorf("options (-want +got):\n%s", d)
	}
}

func TestUpdateNoChanges(t *testing.T) {
	api := &fakeFormsAPI{form: remoteForm(), loc: drive.FileLocation{ParentID: "folder-1"}}
	state := baseState(t)
	got, resp := runUpdate(t, api, state, state)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	wantCalls := []string{"GetForm", "GetForm", "GetFileLocation"}
	if d := cmp.Diff(wantCalls, api.calls); d != "" {
		t.Errorf("calls (-want +got):\n%s", d)
	}
	if d := cmp.Diff(items(t, state), items(t, got)); d != "" {
		t.Errorf("items changed (-want +got):\n%s", d)
	}
}

func TestUpdateRemoteDrift(t *testing.T) {
	// Someone reordered the items and changed a title outside Terraform.
	remote := remoteForm()
	remote.Items[0], remote.Items[1] = remote.Items[1], remote.Items[0]
	remote.Items[2].Title = "edited"
	api := &fakeFormsAPI{form: remote, loc: drive.FileLocation{ParentID: "folder-1"}}
	state := baseState(t)
	got, resp := runUpdate(t, api, state, state)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	var titles []string
	for _, it := range api.form.Items {
		titles = append(titles, it.ItemId+":"+it.Title)
	}
	if d := cmp.Diff([]string{"item-a:A", "item-b:B", "item-s:S"}, titles); d != "" {
		t.Errorf("remote items (-want +got):\n%s", d)
	}
	if d := cmp.Diff(items(t, state), items(t, got)); d != "" {
		t.Errorf("items (-want +got):\n%s", d)
	}
}

func TestUpdateRevisionConflict(t *testing.T) {
	api := &fakeFormsAPI{form: remoteForm(), loc: drive.FileLocation{ParentID: "folder-1"}, editBeforeBatch: true}
	state := baseState(t)
	plan := baseState(t)
	plan.Title = types.StringValue("T2")
	_, resp := runUpdate(t, api, state, plan)
	if !resp.Diagnostics.HasError() {
		t.Fatal("want an error when the form changed after GetForm")
	}
	if !strings.Contains(fmt.Sprint(resp.Diagnostics), "revision mismatch") {
		t.Errorf("diagnostics = %v", resp.Diagnostics)
	}
	if slices.Contains(api.calls, "SetPublishSettings(true,true)") {
		t.Error("publish settings changed after a failed batchUpdate")
	}
}

func TestUpdateFolderUnchanged(t *testing.T) {
	api := &fakeFormsAPI{form: remoteForm(), loc: drive.FileLocation{ParentID: "folder-1"}}
	state := baseState(t)
	plan := baseState(t)
	plan.Published, plan.AcceptingResponses = types.BoolValue(false), types.BoolValue(false)
	got, resp := runUpdate(t, api, state, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	wantCalls := []string{"GetForm", "SetPublishSettings(false,false)", "GetForm", "GetFileLocation"}
	if d := cmp.Diff(wantCalls, api.calls); d != "" {
		t.Errorf("calls (-want +got):\n%s", d)
	}
	if got.Published.ValueBool() || got.AcceptingResponses.ValueBool() {
		t.Errorf("published=%s accepting=%s, want false false", got.Published, got.AcceptingResponses)
	}
}

// An imported form may be invisible to drive.file. Updates that keep
// folder_id must not need Drive.
func TestUpdateFolderUnchangedWithoutDriveAccess(t *testing.T) {
	api := &fakeFormsAPI{
		form:   remoteForm(),
		loc:    drive.FileLocation{ParentID: "folder-1"},
		locErr: &gapi.Error{Code: http.StatusNotFound, Message: "File not found"},
	}
	state := baseState(t)
	plan := baseState(t)
	plan.Title = types.StringValue("T2")
	got, resp := runUpdate(t, api, state, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	wantCalls := []string{"GetForm", "BatchUpdate", "GetForm", "GetFileLocation"}
	if d := cmp.Diff(wantCalls, api.calls); d != "" {
		t.Errorf("calls (-want +got):\n%s", d)
	}
	if got.Title.ValueString() != "T2" || got.FolderID.ValueString() != "folder-1" {
		t.Errorf("title=%s folder=%s, want T2 folder-1", got.Title, got.FolderID)
	}
}

// When a step after batchUpdate fails, the state must still record the new
// items' IDs, or the next apply would recreate them.
func TestUpdatePartialFailureKeepsNewIDs(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*fakeFormsAPI, *formResourceModel)
	}{
		{"publish fails", func(api *fakeFormsAPI, plan *formResourceModel) {
			api.publishErr = errors.New("publish refused")
			plan.AcceptingResponses = types.BoolValue(false)
		}},
		{"move fails", func(api *fakeFormsAPI, plan *formResourceModel) {
			plan.FolderID = types.StringValue("folder-2")
			api.moveErr = errors.New("move refused")
		}},
		{"rename fails", func(api *fakeFormsAPI, plan *formResourceModel) {
			plan.DocumentTitle = types.StringValue("doc2")
			api.renameErr = errors.New("rename refused")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := &fakeFormsAPI{form: remoteForm(), loc: drive.FileLocation{ParentID: "folder-1"}}
			state := baseState(t)
			stateItems := items(t, state)
			newItem := unknownIDs(tfItem("n", "paragraph", "N", "", ""))
			plan := tfForm(t, "T", "folder-1", true, true, append(stateItems, newItem)...)
			tt.mutate(api, &plan)

			ctx := context.Background()
			s := resourceSchema(t)
			r := &formResource{forms: api, drive: api}
			req := resource.UpdateRequest{State: toState(t, s, &state), Plan: toPlan(t, s, &plan)}
			resp := resource.UpdateResponse{State: tfsdk.State{Schema: s, Raw: req.Plan.Raw}}
			r.Update(ctx, req, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatal("want an error")
			}
			var got formResourceModel
			if diags := resp.State.Get(ctx, &got); diags.HasError() {
				t.Fatalf("state: %v", diags)
			}
			gotItems := items(t, got)
			if len(gotItems) != 4 {
				t.Fatalf("state has %d items, want 4", len(gotItems))
			}
			n := gotItems[3]
			if n.Key.ValueString() != "n" || n.ItemID.ValueString() != "new-item-1" || n.QuestionID.ValueString() != "new-q-1" {
				t.Errorf("new item = key %s item_id %s question_id %s, want n new-item-1 new-q-1", n.Key, n.ItemID, n.QuestionID)
			}
			// The state reflects the form, not the failed part of the plan.
			if !got.AcceptingResponses.ValueBool() || got.FolderID.ValueString() == "folder-2" ||
				got.DocumentTitle.ValueString() != "doc" {
				t.Errorf("accepting=%s folder=%s document_title=%s, want the remote values",
					got.AcceptingResponses, got.FolderID, got.DocumentTitle)
			}
		})
	}
}

func TestUpdateDocumentTitle(t *testing.T) {
	api := &fakeFormsAPI{form: remoteForm(), loc: drive.FileLocation{ParentID: "folder-1"}}
	state := baseState(t)
	// Change the title and the items with the document title, so the rename
	// must not break batchUpdate's revision check.
	plan := tfForm(t, "T2", "folder-1", true, true,
		append(items(t, state), unknownIDs(tfItem("n", "paragraph", "N", "", "")))...)
	plan.DocumentTitle = types.StringValue("doc2")
	got, resp := runUpdate(t, api, state, plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Update: %v", resp.Diagnostics)
	}
	wantCalls := []string{"GetForm", "BatchUpdate", "RenameFile(doc2)", "GetForm", "GetFileLocation"}
	if d := cmp.Diff(wantCalls, api.calls); d != "" {
		t.Errorf("calls (-want +got):\n%s", d)
	}
	for _, r := range api.batches[0].Requests {
		if r.UpdateFormInfo != nil && (strings.Contains(r.UpdateFormInfo.UpdateMask, "documentTitle") || r.UpdateFormInfo.Info.DocumentTitle != "") {
			t.Errorf("batchUpdate sets the document title: mask %q", r.UpdateFormInfo.UpdateMask)
		}
	}
	if got.DocumentTitle.ValueString() != "doc2" || got.Title.ValueString() != "T2" {
		t.Errorf("document_title=%s title=%s, want doc2 T2", got.DocumentTitle, got.Title)
	}
}

func TestUpdateDocumentTitleUnchanged(t *testing.T) {
	tests := []struct {
		name  string
		title types.String
	}{
		{"same", types.StringValue("doc")},
		{"unknown", types.StringUnknown()},
		{"empty", types.StringValue("")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := &fakeFormsAPI{form: remoteForm(), loc: drive.FileLocation{ParentID: "folder-1"}}
			state := baseState(t)
			plan := baseState(t)
			plan.Title = types.StringValue("T2")
			plan.DocumentTitle = tt.title
			_, resp := runUpdate(t, api, state, plan)
			if resp.Diagnostics.HasError() {
				t.Fatalf("Update: %v", resp.Diagnostics)
			}
			for _, c := range api.calls {
				if strings.HasPrefix(c, "RenameFile") {
					t.Errorf("unexpected %s", c)
				}
			}
		})
	}
}

func TestUpdateLegacyPublish(t *testing.T) {
	tests := []struct {
		name      string
		accepting bool
		wantErr   bool
	}{
		{"keeps legacy publish", true, false},
		{"cannot stop accepting", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			remote := remoteForm()
			remote.PublishSettings = nil
			api := &fakeFormsAPI{form: remote, loc: drive.FileLocation{ParentID: "folder-1"}}
			state := baseState(t)
			plan := baseState(t)
			plan.AcceptingResponses = types.BoolValue(tt.accepting)
			plan.Title = types.StringValue("T2")
			_, resp := runUpdate(t, api, state, plan)
			if resp.Diagnostics.HasError() != tt.wantErr {
				t.Fatalf("diagnostics = %v, want error %t", resp.Diagnostics, tt.wantErr)
			}
			if tt.wantErr && len(api.batches) > 0 {
				t.Error("a refused legacy plan still wrote the form")
			}
			for _, c := range api.calls {
				if strings.HasPrefix(c, "SetPublishSettings") {
					t.Errorf("legacy form got %s", c)
				}
			}
		})
	}
}

func runModifyPlan(t *testing.T, state, plan *formResourceModel) (formResourceModel, resource.ModifyPlanResponse) {
	t.Helper()
	ctx := context.Background()
	s := resourceSchema(t)
	req := resource.ModifyPlanRequest{State: toState(t, s, state), Plan: toPlan(t, s, plan)}
	resp := resource.ModifyPlanResponse{Plan: req.Plan}
	(&formResource{}).ModifyPlan(ctx, req, &resp)
	var got formResourceModel
	if !resp.Diagnostics.HasError() && !resp.Plan.Raw.IsNull() {
		if diags := resp.Plan.Get(ctx, &got); diags.HasError() {
			t.Fatalf("plan: %v", diags)
		}
	}
	return got, resp
}

// unknownIDs returns item with its IDs unknown, as the framework plans them.
func unknownIDs(it formItemModel) formItemModel {
	it.ItemID, it.QuestionID = types.StringUnknown(), types.StringUnknown()
	return it
}

func idsOf(t *testing.T, m formResourceModel) []string {
	t.Helper()
	var out []string
	for _, it := range items(t, m) {
		out = append(out, it.ItemID.String()+"/"+it.QuestionID.String())
	}
	return out
}

func TestModifyPlanCarriesIDs(t *testing.T) {
	state := baseState(t)
	plan := tfForm(t, "T", "folder-1", true, true,
		unknownIDs(tfItem("s", "section", "S", "", "")),
		unknownIDs(tfItem("a", "short_answer", "A2", "", "")),
		unknownIDs(tfItem("b", "paragraph", "B", "", "")), // type changed
		unknownIDs(tfItem("n", "dropdown", "N", "", "", "1")),
		unknownIDs(tfItem("n2", "section", "N2", "", "")),
	)
	got, resp := runModifyPlan(t, &state, &plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("ModifyPlan: %v", resp.Diagnostics)
	}
	want := []string{
		`"item-s"/<null>`,
		`"item-a"/"q-a"`,
		`<unknown>/<unknown>`,
		`<unknown>/<unknown>`,
		`<unknown>/<null>`,
	}
	if d := cmp.Diff(want, idsOf(t, got)); d != "" {
		t.Errorf("ids (-want +got):\n%s", d)
	}
}

func TestModifyPlanCreate(t *testing.T) {
	plan := tfForm(t, "T", "", true, true,
		unknownIDs(tfItem("a", "short_answer", "A", "", "")),
		unknownIDs(tfItem("s", "section", "S", "", "")),
	)
	got, resp := runModifyPlan(t, nil, &plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("ModifyPlan: %v", resp.Diagnostics)
	}
	if d := cmp.Diff([]string{`<unknown>/<unknown>`, `<unknown>/<null>`}, idsOf(t, got)); d != "" {
		t.Errorf("ids (-want +got):\n%s", d)
	}
}

func TestModifyPlanUnknownKey(t *testing.T) {
	state := baseState(t)
	it := unknownIDs(tfItem("a", "short_answer", "A", "", ""))
	it.Key = types.StringUnknown()
	plan := tfForm(t, "T", "folder-1", true, true, it)
	got, resp := runModifyPlan(t, &state, &plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("ModifyPlan: %v", resp.Diagnostics)
	}
	if d := cmp.Diff([]string{`<unknown>/<unknown>`}, idsOf(t, got)); d != "" {
		t.Errorf("ids (-want +got):\n%s", d)
	}
}

func TestModifyPlanUnknownItems(t *testing.T) {
	state := baseState(t)
	plan := baseState(t)
	plan.Items = types.ListUnknown(itemObjectType())
	got, resp := runModifyPlan(t, &state, &plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("ModifyPlan: %v", resp.Diagnostics)
	}
	if !got.Items.IsUnknown() {
		t.Errorf("items = %s, want unknown", got.Items)
	}
}

func TestModifyPlanDestroy(t *testing.T) {
	state := baseState(t)
	_, resp := runModifyPlan(t, &state, nil)
	if resp.Diagnostics.HasError() {
		t.Fatalf("ModifyPlan: %v", resp.Diagnostics)
	}
	if !resp.Plan.Raw.IsNull() {
		t.Errorf("destroy plan changed: %s", resp.Plan.Raw)
	}
}

// Changing document_title renames the file in place; it must not replace the
// form, which would lose its responses.
func TestModifyPlanDocumentTitleInPlace(t *testing.T) {
	ctx := context.Background()
	state := baseState(t)
	plan := baseState(t)
	plan.DocumentTitle = types.StringValue("doc2")
	got, resp := runModifyPlan(t, &state, &plan)
	if resp.Diagnostics.HasError() {
		t.Fatalf("ModifyPlan: %v", resp.Diagnostics)
	}
	if len(resp.RequiresReplace) > 0 {
		t.Errorf("ModifyPlan requires replace: %v", resp.RequiresReplace)
	}
	if got.DocumentTitle.ValueString() != "doc2" {
		t.Errorf("document_title = %s, want doc2", got.DocumentTitle)
	}

	attr, ok := resourceSchema(t).Attributes["document_title"].(schema.StringAttribute)
	if !ok {
		t.Fatal("document_title is not a string attribute")
	}
	for _, m := range attr.PlanModifiers {
		req := planmodifier.StringRequest{
			Path:        path.Root("document_title"),
			StateValue:  types.StringValue("doc"),
			PlanValue:   types.StringValue("doc2"),
			ConfigValue: types.StringValue("doc2"),
			State:       toState(t, resourceSchema(t), &state),
			Plan:        toPlan(t, resourceSchema(t), &plan),
		}
		var mresp planmodifier.StringResponse
		mresp.PlanValue = req.PlanValue
		m.PlanModifyString(ctx, req, &mresp)
		if mresp.RequiresReplace {
			t.Errorf("plan modifier %q requires replace", m.Description(ctx))
		}
	}
}

func TestImportState(t *testing.T) {
	ctx := context.Background()
	s := resourceSchema(t)
	resp := resource.ImportStateResponse{State: toState(t, s, nil)}
	(&formResource{}).ImportState(ctx, resource.ImportStateRequest{ID: "form-9"}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("ImportState: %v", resp.Diagnostics)
	}
	var id types.String
	if diags := resp.State.GetAttribute(ctx, path.Root("id"), &id); diags.HasError() {
		t.Fatalf("id: %v", diags)
	}
	if id.ValueString() != "form-9" {
		t.Errorf("id = %s, want form-9", id)
	}
}
