package provider

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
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

// fakeFormsClient is an in-memory Forms and Drive API. It understands the
// batchUpdate requests that Create sends.
type fakeFormsClient struct {
	forms   map[string]*formsapi.Form
	locs    map[string]drive.FileLocation
	nextID  int
	calls   []string
	legacy  bool // create forms without publish settings
	batchFn func() error

	getFormErr error
	locErr     error
	trashErr   error
	renameErr  error
}

var (
	_ forms.API = (*fakeFormsClient)(nil)
	_ drive.API = (*fakeFormsClient)(nil)
)

// fakeAPI is a fake that serves both the Forms and the Drive API.
type fakeAPI interface {
	forms.API
	drive.API
}

func newFakeFormsClient() *fakeFormsClient {
	return &fakeFormsClient{forms: map[string]*formsapi.Form{}, locs: map[string]drive.FileLocation{}}
}

func apiErr(code int) error {
	return fmt.Errorf("wrapped: %w", &gapi.Error{Code: code, Message: http.StatusText(code)})
}

func (c *fakeFormsClient) id(prefix string) string {
	c.nextID++
	return fmt.Sprintf("%s-%d", prefix, c.nextID)
}

func (c *fakeFormsClient) GetForm(_ context.Context, formID string) (*formsapi.Form, error) {
	c.calls = append(c.calls, "GetForm")
	if c.getFormErr != nil {
		return nil, c.getFormErr
	}
	f, ok := c.forms[formID]
	if !ok {
		return nil, apiErr(http.StatusNotFound)
	}
	return f, nil
}

func (c *fakeFormsClient) CreateForm(_ context.Context, title, documentTitle string) (*formsapi.Form, error) {
	c.calls = append(c.calls, "CreateForm")
	id := c.id("form")
	if documentTitle == "" {
		documentTitle = title
	}
	f := &formsapi.Form{
		FormId:       id,
		Info:         &formsapi.Info{Title: title, DocumentTitle: documentTitle},
		ResponderUri: "https://docs.google.com/forms/d/e/" + id + "/viewform",
		Settings:     &formsapi.FormSettings{},
	}
	if !c.legacy {
		f.PublishSettings = &formsapi.PublishSettings{PublishState: &formsapi.PublishState{}}
	}
	c.forms[id] = f
	c.locs[id] = drive.FileLocation{ParentID: "my-drive-root"}
	// Return a copy so later changes do not leak into the response.
	cp := *f
	cp.Info = &formsapi.Info{Title: f.Info.Title, DocumentTitle: f.Info.DocumentTitle}
	return &cp, nil
}

func (c *fakeFormsClient) BatchUpdate(_ context.Context, formID string, req *formsapi.BatchUpdateFormRequest) (*formsapi.BatchUpdateFormResponse, error) {
	c.calls = append(c.calls, "BatchUpdate")
	if c.batchFn != nil {
		if err := c.batchFn(); err != nil {
			return nil, err
		}
	}
	f, ok := c.forms[formID]
	if !ok {
		return nil, apiErr(http.StatusNotFound)
	}
	for _, r := range req.Requests {
		switch {
		case r.CreateItem != nil:
			it := *r.CreateItem.Item
			it.ItemId = c.id("item")
			if it.QuestionItem != nil {
				q := *it.QuestionItem.Question
				q.QuestionId = c.id("question")
				it.QuestionItem = &formsapi.QuestionItem{Question: &q}
			}
			i := int(r.CreateItem.Location.Index)
			if i > len(f.Items) {
				return nil, fmt.Errorf("createItem index %d out of range", i)
			}
			f.Items = slices.Insert(f.Items, i, &it)
		case r.UpdateFormInfo != nil:
			for _, m := range strings.Split(r.UpdateFormInfo.UpdateMask, ",") {
				switch m {
				case "title":
					f.Info.Title = r.UpdateFormInfo.Info.Title
				case "description":
					f.Info.Description = r.UpdateFormInfo.Info.Description
				}
			}
		case r.UpdateSettings != nil:
			f.Settings.EmailCollectionType = r.UpdateSettings.Settings.EmailCollectionType
		default:
			return nil, fmt.Errorf("fake: unsupported request %+v", r)
		}
	}
	return &formsapi.BatchUpdateFormResponse{}, nil
}

func (c *fakeFormsClient) SetPublishSettings(_ context.Context, formID string, published, accepting bool) error {
	c.calls = append(c.calls, "SetPublishSettings")
	f, ok := c.forms[formID]
	if !ok {
		return apiErr(http.StatusNotFound)
	}
	f.PublishSettings = &formsapi.PublishSettings{PublishState: &formsapi.PublishState{IsPublished: published, IsAcceptingResponses: accepting}}
	return nil
}

func (c *fakeFormsClient) TrashFile(_ context.Context, formID string) error {
	c.calls = append(c.calls, "TrashFile")
	if c.trashErr != nil {
		return c.trashErr
	}
	loc, ok := c.locs[formID]
	if !ok {
		return apiErr(http.StatusNotFound)
	}
	loc.Trashed = true
	c.locs[formID] = loc
	return nil
}

func (c *fakeFormsClient) GetFileLocation(_ context.Context, fileID string) (drive.FileLocation, error) {
	c.calls = append(c.calls, "GetFileLocation")
	if c.locErr != nil {
		return drive.FileLocation{}, c.locErr
	}
	loc, ok := c.locs[fileID]
	if !ok {
		return drive.FileLocation{}, apiErr(http.StatusNotFound)
	}
	return loc, nil
}

func (c *fakeFormsClient) MoveFile(_ context.Context, fileID, from, to string) error {
	c.calls = append(c.calls, "MoveFile")
	loc, ok := c.locs[fileID]
	if !ok {
		return apiErr(http.StatusNotFound)
	}
	if loc.ParentID != from {
		return fmt.Errorf("fake: move from %q but parent is %q", from, loc.ParentID)
	}
	loc.ParentID = to
	if strings.HasPrefix(to, "shared-") {
		loc.DriveID = to
	}
	c.locs[fileID] = loc
	return nil
}

// RenameFile renames the Drive file, which is also the form's document title.
func (c *fakeFormsClient) RenameFile(_ context.Context, fileID, name string) error {
	c.calls = append(c.calls, "RenameFile")
	if c.renameErr != nil {
		return c.renameErr
	}
	f, ok := c.forms[fileID]
	if !ok {
		return apiErr(http.StatusNotFound)
	}
	f.Info.DocumentTitle = name
	return nil
}

// --- helpers ---

func formSchema(t *testing.T) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	NewFormResource().Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Schema() diagnostics: %v", resp.Diagnostics)
	}
	return resp.Schema
}

// rawOf encodes m with the resource schema.
func rawOf(t *testing.T, m formResourceModel) tftypes.Value {
	t.Helper()
	ctx := context.Background()
	s := formSchema(t)
	st := tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(ctx), nil)}
	if d := st.Set(ctx, &m); d.HasError() {
		t.Fatalf("encode model: %v", d)
	}
	return st.Raw
}

func emptyState(t *testing.T) tfsdk.State {
	t.Helper()
	s := formSchema(t)
	return tfsdk.State{Schema: s, Raw: tftypes.NewValue(s.Type().TerraformType(context.Background()), nil)}
}

func decodeState(t *testing.T, st tfsdk.State) formResourceModel {
	t.Helper()
	var m formResourceModel
	if d := st.Get(context.Background(), &m); d.HasError() {
		t.Fatalf("decode state: %v", d)
	}
	return m
}

func stringList(t *testing.T, vals ...string) types.List {
	t.Helper()
	if vals == nil {
		vals = []string{}
	}
	l, d := types.ListValueFrom(context.Background(), types.StringType, vals)
	if d.HasError() {
		t.Fatalf("list: %v", d)
	}
	return l
}

func itemList(t *testing.T, items ...formItemModel) types.List {
	t.Helper()
	l, d := types.ListValueFrom(context.Background(), itemObjectType(), items)
	if d.HasError() {
		t.Fatalf("items: %v", d)
	}
	return l
}

// planItem is an items element as it appears in a plan: defaults applied and
// IDs unknown.
func planItem(key string, typ forms.ItemType, title string, required bool, opts types.List) formItemModel {
	return formItemModel{
		Key:         types.StringValue(key),
		Type:        types.StringValue(string(typ)),
		Title:       types.StringValue(title),
		Description: types.StringValue(""),
		Required:    types.BoolValue(required),
		Options:     opts,
		ItemID:      types.StringUnknown(),
		QuestionID:  types.StringUnknown(),
	}
}

func basePlan(t *testing.T) formResourceModel {
	t.Helper()
	return formResourceModel{
		ID:                  types.StringUnknown(),
		Title:               types.StringValue("Survey"),
		DocumentTitle:       types.StringUnknown(),
		Description:         types.StringValue("Tell us"),
		EmailCollectionType: types.StringValue("VERIFIED"),
		Published:           types.BoolValue(true),
		AcceptingResponses:  types.BoolValue(true),
		FolderID:            types.StringUnknown(),
		DriveID:             types.StringUnknown(),
		ResponderURI:        types.StringUnknown(),
		EditURI:             types.StringUnknown(),
		Items: itemList(t,
			planItem("name", forms.ShortAnswer, "Name", true, types.ListNull(types.StringType)),
			planItem("color", forms.Radio, "Color", false, stringList(t, "red", "blue")),
			planItem("more", forms.Section, "", false, types.ListNull(types.StringType)),
			planItem("note", forms.Paragraph, "Note", false, types.ListNull(types.StringType)),
		),
	}
}

func newTestResource(c fakeAPI) *formResource {
	r := &formResource{}
	var resp resource.ConfigureResponse
	r.Configure(context.Background(), resource.ConfigureRequest{ProviderData: &clients{forms: c, drive: c}}, &resp)
	return r
}

func create(t *testing.T, r *formResource, plan formResourceModel) (tfsdk.State, diag.Diagnostics) {
	t.Helper()
	s := formSchema(t)
	req := resource.CreateRequest{Plan: tfsdk.Plan{Schema: s, Raw: rawOf(t, plan)}}
	resp := resource.CreateResponse{State: emptyState(t)}
	r.Create(context.Background(), req, &resp)
	return resp.State, resp.Diagnostics
}

func read(t *testing.T, r *formResource, st tfsdk.State) (tfsdk.State, diag.Diagnostics) {
	t.Helper()
	resp := resource.ReadResponse{State: tfsdk.State{Schema: st.Schema, Raw: st.Raw.Copy()}}
	r.Read(context.Background(), resource.ReadRequest{State: st}, &resp)
	return resp.State, resp.Diagnostics
}

func del(t *testing.T, r *formResource, st tfsdk.State) diag.Diagnostics {
	t.Helper()
	resp := resource.DeleteResponse{State: tfsdk.State{Schema: st.Schema, Raw: st.Raw.Copy()}}
	r.Delete(context.Background(), resource.DeleteRequest{State: st}, &resp)
	return resp.Diagnostics
}

func mustCreate(t *testing.T, r *formResource, plan formResourceModel) tfsdk.State {
	t.Helper()
	st, d := create(t, r, plan)
	if d.HasError() {
		t.Fatalf("Create diagnostics: %v", d)
	}
	return st
}

func hasSummary(d diag.Diagnostics, sev diag.Severity, substr string) bool {
	for _, x := range d {
		if x.Severity() == sev && strings.Contains(x.Summary()+" "+x.Detail(), substr) {
			return true
		}
	}
	return false
}

// --- Create / Read / Delete ---

func TestFormResourceCreateReadDelete(t *testing.T) {
	ctx := context.Background()
	c := newFakeFormsClient()
	r := newTestResource(c)

	plan := basePlan(t)
	plan.FolderID = types.StringValue("shared-drive-1")
	st := mustCreate(t, r, plan)

	got := decodeState(t, st)
	id := got.ID.ValueString()
	if id == "" {
		t.Fatal("id is empty")
	}
	checks := map[string][2]string{
		"title":                 {got.Title.ValueString(), "Survey"},
		"document_title":        {got.DocumentTitle.ValueString(), "Survey"},
		"description":           {got.Description.ValueString(), "Tell us"},
		"email_collection_type": {got.EmailCollectionType.ValueString(), "VERIFIED"},
		"folder_id":             {got.FolderID.ValueString(), "shared-drive-1"},
		"drive_id":              {got.DriveID.ValueString(), "shared-drive-1"},
		"edit_uri":              {got.EditURI.ValueString(), "https://docs.google.com/forms/d/" + id + "/edit"},
		"responder_uri":         {got.ResponderURI.ValueString(), c.forms[id].ResponderUri},
	}
	for name, v := range checks {
		if v[0] != v[1] {
			t.Errorf("%s = %q, want %q", name, v[0], v[1])
		}
	}
	if !got.Published.ValueBool() || !got.AcceptingResponses.ValueBool() {
		t.Errorf("published/accepting = %v/%v, want true/true", got.Published, got.AcceptingResponses)
	}
	ps := c.forms[id].PublishSettings.PublishState
	if !ps.IsPublished || !ps.IsAcceptingResponses {
		t.Errorf("remote publish state = %+v, want published and accepting", ps)
	}

	items, d := got.itemModels(ctx)
	if d.HasError() {
		t.Fatal(d)
	}
	wantKeys := []string{"name", "color", "more", "note"}
	if len(items) != len(wantKeys) {
		t.Fatalf("got %d items, want %d", len(items), len(wantKeys))
	}
	for i, it := range items {
		if it.Key.ValueString() != wantKeys[i] {
			t.Errorf("items[%d].key = %q, want %q", i, it.Key.ValueString(), wantKeys[i])
		}
		if it.ItemID.ValueString() != c.forms[id].Items[i].ItemId {
			t.Errorf("items[%d].item_id = %q, want %q", i, it.ItemID.ValueString(), c.forms[id].Items[i].ItemId)
		}
	}
	if !items[0].Options.IsNull() {
		t.Errorf("short_answer options = %v, want null", items[0].Options)
	}
	if !items[2].QuestionID.IsNull() {
		t.Errorf("section question_id = %v, want null", items[2].QuestionID)
	}
	if items[1].QuestionID.IsNull() || !items[1].Required.Equal(types.BoolValue(false)) {
		t.Errorf("radio item = %+v", items[1])
	}

	// Read right after Create finds nothing to change.
	st2, d := read(t, r, st)
	if d.HasError() || d.WarningsCount() > 0 {
		t.Fatalf("Read diagnostics: %v", d)
	}
	if !st2.Raw.Equal(st.Raw) {
		t.Errorf("Read changed the state:\n got %v\nwant %v", st2.Raw, st.Raw)
	}

	if d := del(t, r, st); d.HasError() {
		t.Fatalf("Delete diagnostics: %v", d)
	}
	if !c.locs[id].Trashed {
		t.Error("form was not trashed")
	}

	// A trashed form is removed from the state on the next Read.
	st3, d := read(t, r, st)
	if d.HasError() {
		t.Fatalf("Read diagnostics: %v", d)
	}
	if !st3.Raw.IsNull() {
		t.Errorf("state after reading a trashed form = %v, want removed", st3.Raw)
	}
	if !hasSummary(d, diag.SeverityWarning, "trash") {
		t.Errorf("want a trash warning, got %v", d)
	}
}

func TestFormResourceCreateWithoutFolder(t *testing.T) {
	c := newFakeFormsClient()
	r := newTestResource(c)
	st := mustCreate(t, r, basePlan(t))
	got := decodeState(t, st)
	if got.FolderID.ValueString() != "my-drive-root" || !got.DriveID.IsNull() {
		t.Errorf("folder_id/drive_id = %v/%v, want my-drive-root/null", got.FolderID, got.DriveID)
	}
	if slices.Contains(c.calls, "MoveFile") {
		t.Error("MoveFile called without folder_id")
	}
}

func TestFormResourceCreateUnpublished(t *testing.T) {
	c := newFakeFormsClient()
	r := newTestResource(c)
	plan := basePlan(t)
	plan.Published = types.BoolValue(false)
	plan.AcceptingResponses = types.BoolValue(false)
	got := decodeState(t, mustCreate(t, r, plan))
	if got.Published.ValueBool() || got.AcceptingResponses.ValueBool() {
		t.Errorf("published/accepting = %v/%v, want false/false", got.Published, got.AcceptingResponses)
	}
}

func TestFormResourceCreateFailureKeepsID(t *testing.T) {
	c := newFakeFormsClient()
	c.batchFn = func() error { return apiErr(http.StatusInternalServerError) }
	r := newTestResource(c)

	st, d := create(t, r, basePlan(t))
	if !d.HasError() {
		t.Fatal("Create succeeded, want an error")
	}
	got := decodeState(t, st)
	if got.ID.ValueString() != "form-1" {
		t.Errorf("id in state = %v, want form-1 so the resource is tainted", got.ID)
	}
	if !st.Raw.IsFullyKnown() {
		t.Errorf("partial state has unknown values: %v", st.Raw)
	}
}

func TestFormResourceCreateLegacy(t *testing.T) {
	c := newFakeFormsClient()
	c.legacy = true
	r := newTestResource(c)
	got := decodeState(t, mustCreate(t, r, basePlan(t)))
	if slices.Contains(c.calls, "SetPublishSettings") {
		t.Error("SetPublishSettings called for a legacy form")
	}
	if !got.Published.ValueBool() || !got.AcceptingResponses.ValueBool() {
		t.Errorf("published/accepting = %v/%v, want true/true", got.Published, got.AcceptingResponses)
	}

	plan := basePlan(t)
	plan.Published = types.BoolValue(false)
	plan.AcceptingResponses = types.BoolValue(false)
	if _, d := create(t, r, plan); !d.HasError() {
		t.Error("unpublishing a legacy form succeeded, want an error")
	}
}

func TestFormResourceReadLegacyKeepsAccepting(t *testing.T) {
	c := newFakeFormsClient()
	r := newTestResource(c)
	plan := basePlan(t)
	st := mustCreate(t, r, plan)
	id := decodeState(t, st).ID.ValueString()

	// The form has no publish settings; accepting_responses keeps the state.
	c.forms[id].PublishSettings = nil
	m := decodeState(t, st)
	m.AcceptingResponses = types.BoolValue(false)
	st.Raw = rawOf(t, m)
	st2, d := read(t, r, st)
	if d.HasError() {
		t.Fatal(d)
	}
	got := decodeState(t, st2)
	if !got.Published.ValueBool() || got.AcceptingResponses.ValueBool() {
		t.Errorf("published/accepting = %v/%v, want true/false", got.Published, got.AcceptingResponses)
	}
}

func TestFormResourceReadNotFound(t *testing.T) {
	c := newFakeFormsClient()
	r := newTestResource(c)
	st := mustCreate(t, r, basePlan(t))
	delete(c.forms, decodeState(t, st).ID.ValueString())

	st2, d := read(t, r, st)
	if d.HasError() {
		t.Fatal(d)
	}
	if !st2.Raw.IsNull() {
		t.Errorf("state = %v, want removed", st2.Raw)
	}
}

func TestFormResourceReadDriveDenied(t *testing.T) {
	for _, code := range []int{http.StatusForbidden, http.StatusNotFound} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			c := newFakeFormsClient()
			r := newTestResource(c)
			plan := basePlan(t)
			plan.FolderID = types.StringValue("shared-drive-1")
			st := mustCreate(t, r, plan)

			c.locErr = apiErr(code)
			st2, d := read(t, r, st)
			if d.HasError() {
				t.Fatalf("Read failed: %v", d)
			}
			if !hasSummary(d, diag.SeverityWarning, "https://www.googleapis.com/auth/drive") {
				t.Errorf("want a drive scope warning, got %v", d)
			}
			got := decodeState(t, st2)
			if got.FolderID.ValueString() != "shared-drive-1" || got.DriveID.ValueString() != "shared-drive-1" {
				t.Errorf("folder_id/drive_id = %v/%v, want previous values", got.FolderID, got.DriveID)
			}
		})
	}
}

func TestFormResourceReadOtherDriveErrorFails(t *testing.T) {
	c := newFakeFormsClient()
	r := newTestResource(c)
	st := mustCreate(t, r, basePlan(t))
	c.locErr = apiErr(http.StatusInternalServerError)
	if _, d := read(t, r, st); !d.HasError() {
		t.Error("Read succeeded, want an error")
	}
}

func TestFormResourceReadDrift(t *testing.T) {
	c := newFakeFormsClient()
	r := newTestResource(c)
	st := mustCreate(t, r, basePlan(t))
	f := c.forms[decodeState(t, st).ID.ValueString()]

	// Edited in the UI: a title change and a new question at the front.
	f.Info.Title = "Edited"
	f.Items[0].Title = "Your name"
	added := &formsapi.Item{ItemId: "ui-item", Title: "Added", QuestionItem: &formsapi.QuestionItem{
		Question: &formsapi.Question{QuestionId: "ui-q", TextQuestion: &formsapi.TextQuestion{}},
	}}
	f.Items = slices.Insert(f.Items, 0, added)

	st2, d := read(t, r, st)
	if d.HasError() {
		t.Fatal(d)
	}
	got := decodeState(t, st2)
	if got.Title.ValueString() != "Edited" {
		t.Errorf("title = %q, want Edited", got.Title.ValueString())
	}
	items, _ := got.itemModels(context.Background())
	var keys []string
	for _, it := range items {
		keys = append(keys, it.Key.ValueString())
	}
	if want := []string{"ui-item", "name", "color", "more", "note"}; !slices.Equal(keys, want) {
		t.Errorf("keys = %v, want %v", keys, want)
	}
	if items[1].Title.ValueString() != "Your name" {
		t.Errorf("items[1].title = %q, want Your name", items[1].Title.ValueString())
	}
}

func TestFormResourceDelete(t *testing.T) {
	tests := []struct {
		name       string
		trashErr   error
		formExists bool
		getFormErr error
		wantErr    bool
		wantWarn   bool
		wantHint   bool
	}{
		{name: "trashed"},
		{name: "drive 404 and form 404", trashErr: apiErr(http.StatusNotFound), wantWarn: true},
		{name: "drive 404 but form exists", trashErr: apiErr(http.StatusNotFound), formExists: true, wantErr: true, wantHint: true},
		{name: "drive 404 and GetForm fails", trashErr: apiErr(http.StatusNotFound), getFormErr: apiErr(http.StatusInternalServerError), wantErr: true},
		{name: "drive 500", trashErr: apiErr(http.StatusInternalServerError), formExists: true, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newFakeFormsClient()
			r := newTestResource(c)
			st := mustCreate(t, r, basePlan(t))
			id := decodeState(t, st).ID.ValueString()
			if tt.trashErr != nil && !tt.formExists {
				delete(c.forms, id)
			}
			c.trashErr = tt.trashErr
			c.getFormErr = tt.getFormErr

			d := del(t, r, st)
			if d.HasError() != tt.wantErr {
				t.Errorf("error = %v, want %v: %v", d.HasError(), tt.wantErr, d)
			}
			if (d.WarningsCount() > 0) != tt.wantWarn {
				t.Errorf("warning = %v, want %v: %v", d.WarningsCount() > 0, tt.wantWarn, d)
			}
			if tt.wantHint && !hasSummary(d, diag.SeverityError, "https://www.googleapis.com/auth/drive") {
				t.Errorf("want a drive scope hint, got %v", d)
			}
		})
	}
}

func TestFormResourceImportState(t *testing.T) {
	r := newTestResource(newFakeFormsClient())
	resp := resource.ImportStateResponse{State: emptyState(t)}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: "abc"}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if got := decodeState(t, resp.State).ID.ValueString(); got != "abc" {
		t.Errorf("id = %q, want abc", got)
	}
}

func TestFormResourceImportThenRead(t *testing.T) {
	c := newFakeFormsClient()
	r := newTestResource(c)
	st := mustCreate(t, r, basePlan(t))
	id := decodeState(t, st).ID.ValueString()

	imported := emptyState(t)
	resp := resource.ImportStateResponse{State: imported}
	r.ImportState(context.Background(), resource.ImportStateRequest{ID: id}, &resp)
	st2, d := read(t, r, resp.State)
	if d.HasError() {
		t.Fatal(d)
	}
	items, _ := decodeState(t, st2).itemModels(context.Background())
	for i, it := range items {
		if it.Key.ValueString() != c.forms[id].Items[i].ItemId {
			t.Errorf("items[%d].key = %q, want the item ID", i, it.Key.ValueString())
		}
	}
}

func TestFormResourceConfigureWrongType(t *testing.T) {
	var resp resource.ConfigureResponse
	(&formResource{}).Configure(context.Background(), resource.ConfigureRequest{ProviderData: "nope"}, &resp)
	if !resp.Diagnostics.HasError() {
		t.Error("want an error for wrong provider data")
	}
}

// --- tfsdk <-> model ---

func TestModelToModel(t *testing.T) {
	ctx := context.Background()
	m := basePlan(t)
	f, d := m.toModel(ctx)
	if d.HasError() {
		t.Fatal(d)
	}
	if f.Title != "Survey" || f.Description != "Tell us" || f.EmailCollectionType != "VERIFIED" || !f.Published || !f.AcceptingResponses {
		t.Errorf("form = %+v", f)
	}
	if f.DocumentTitle != "" || f.ID != "" {
		t.Errorf("unknown values should be empty: %+v", f)
	}
	want := []forms.Item{
		{Key: "name", Type: forms.ShortAnswer, Title: "Name", Required: true},
		{Key: "color", Type: forms.Radio, Title: "Color", Options: []string{"red", "blue"}},
		{Key: "more", Type: forms.Section},
		{Key: "note", Type: forms.Paragraph, Title: "Note"},
	}
	if len(f.Items) != len(want) {
		t.Fatalf("items = %+v", f.Items)
	}
	for i := range want {
		g, w := f.Items[i], want[i]
		if g.Key != w.Key || g.Type != w.Type || g.Title != w.Title || g.Required != w.Required || !slices.Equal(g.Options, w.Options) {
			t.Errorf("items[%d] = %+v, want %+v", i, g, w)
		}
	}
}

func TestModelSetFromModel(t *testing.T) {
	ctx := context.Background()
	prior := []formItemModel{
		planItem("text_empty_opts", forms.ShortAnswer, "A", false, stringList(t)),
		planItem("text_null_opts", forms.ShortAnswer, "B", false, types.ListNull(types.StringType)),
	}
	f := forms.Form{
		ID:           "F",
		Title:        "T",
		ResponderURI: "https://r",
		Published:    true,
		Items: []forms.Item{
			{Key: "text_empty_opts", ItemID: "i1", QuestionID: "q1", Type: forms.ShortAnswer, Title: "A"},
			{Key: "text_null_opts", ItemID: "i2", QuestionID: "q2", Type: forms.ShortAnswer, Title: "B"},
			{Key: "pick", ItemID: "i3", QuestionID: "q3", Type: forms.Dropdown, Title: "C", Options: []string{"x"}},
			{Key: "sec", ItemID: "i4", Type: forms.Section},
		},
	}
	var m formResourceModel
	d := m.setFromModel(ctx, f, drive.FileLocation{ParentID: "P"}, prior)
	if d.HasError() {
		t.Fatal(d)
	}
	if m.EmailCollectionType.ValueString() != emailDoNotCollect {
		t.Errorf("email_collection_type = %v, want %s for an empty API value", m.EmailCollectionType, emailDoNotCollect)
	}
	if m.EditURI.ValueString() != "https://docs.google.com/forms/d/F/edit" || m.FolderID.ValueString() != "P" || !m.DriveID.IsNull() {
		t.Errorf("model = %+v", m)
	}
	items, d := m.itemModels(ctx)
	if d.HasError() {
		t.Fatal(d)
	}
	if items[0].Options.IsNull() || len(items[0].Options.Elements()) != 0 {
		t.Errorf("empty options in prior should stay an empty list, got %v", items[0].Options)
	}
	if !items[1].Options.IsNull() {
		t.Errorf("null options in prior should stay null, got %v", items[1].Options)
	}
	if !items[2].Options.Equal(stringList(t, "x")) {
		t.Errorf("dropdown options = %v", items[2].Options)
	}
	if !items[3].QuestionID.IsNull() {
		t.Errorf("section question_id = %v, want null", items[3].QuestionID)
	}

	// Round trip back to the model.
	back, d := m.toModel(ctx)
	if d.HasError() {
		t.Fatal(d)
	}
	for i := range f.Items {
		g, w := back.Items[i], f.Items[i]
		if g.Key != w.Key || g.ItemID != w.ItemID || g.QuestionID != w.QuestionID || g.Type != w.Type || !slices.Equal(g.Options, w.Options) {
			t.Errorf("round trip items[%d] = %+v, want %+v", i, g, w)
		}
	}
}

// --- ValidateConfig ---

// configItem is an items element as written in a configuration: unset
// optional attributes are null.
func configItem(key, typ string) formItemModel {
	return formItemModel{
		Key:         types.StringValue(key),
		Type:        types.StringValue(typ),
		Title:       types.StringNull(),
		Description: types.StringNull(),
		Required:    types.BoolNull(),
		Options:     types.ListNull(types.StringType),
		ItemID:      types.StringNull(),
		QuestionID:  types.StringNull(),
	}
}

func baseConfig(t *testing.T, items ...formItemModel) formResourceModel {
	t.Helper()
	if items == nil {
		q := configItem("q", "short_answer")
		q.Title = types.StringValue("Q")
		items = []formItemModel{q}
	}
	return formResourceModel{
		ID:                  types.StringNull(),
		Title:               types.StringValue("Survey"),
		DocumentTitle:       types.StringNull(),
		Description:         types.StringNull(),
		EmailCollectionType: types.StringNull(),
		Published:           types.BoolNull(),
		AcceptingResponses:  types.BoolNull(),
		FolderID:            types.StringNull(),
		DriveID:             types.StringNull(),
		ResponderURI:        types.StringNull(),
		EditURI:             types.StringNull(),
		Items:               itemList(t, items...),
	}
}

func TestFormResourceValidateConfig(t *testing.T) {
	titled := func(it formItemModel, title string) formItemModel {
		it.Title = types.StringValue(title)
		return it
	}
	withOpts := func(it formItemModel, opts types.List) formItemModel {
		it.Options = opts
		return it
	}
	required := func(it formItemModel) formItemModel {
		it.Required = types.BoolValue(true)
		return it
	}

	tests := []struct {
		name    string
		mutate  func(*formResourceModel)
		items   []formItemModel
		wantErr string
	}{
		{name: "valid"},
		{
			name:  "section without title",
			items: []formItemModel{configItem("s", "section"), titled(configItem("q", "paragraph"), "Q")},
		},
		{
			name:    "folder root",
			mutate:  func(m *formResourceModel) { m.FolderID = types.StringValue("root") },
			wantErr: `"root"`,
		},
		{
			name:    "unpublished accepting by default",
			mutate:  func(m *formResourceModel) { m.Published = types.BoolValue(false) },
			wantErr: "accepting_responses = false",
		},
		{
			name: "unpublished accepting true",
			mutate: func(m *formResourceModel) {
				m.Published = types.BoolValue(false)
				m.AcceptingResponses = types.BoolValue(true)
			},
			wantErr: "accepting_responses = false",
		},
		{
			name: "unpublished not accepting",
			mutate: func(m *formResourceModel) {
				m.Published = types.BoolValue(false)
				m.AcceptingResponses = types.BoolValue(false)
			},
		},
		{
			name:    "question without title",
			items:   []formItemModel{configItem("q", "short_answer")},
			wantErr: "title is required",
		},
		{
			name:    "duplicate key",
			items:   []formItemModel{titled(configItem("q", "short_answer"), "A"), titled(configItem("q", "paragraph"), "B")},
			wantErr: "duplicate key",
		},
		{
			name:    "choice without options",
			items:   []formItemModel{titled(configItem("c", "radio"), "C")},
			wantErr: "requires at least one option",
		},
		{
			name:  "choice with options",
			items: []formItemModel{withOpts(titled(configItem("c", "checkbox"), "C"), stringList(t, "a", "b"))},
		},
		{
			name:    "required section",
			items:   []formItemModel{required(configItem("s", "section"))},
			wantErr: "section cannot be required",
		},
		{
			name:  "unknown options are skipped",
			items: []formItemModel{withOpts(titled(configItem("c", "radio"), "C"), types.ListUnknown(types.StringType))},
		},
		{
			name:   "unknown items are skipped",
			mutate: func(m *formResourceModel) { m.Items = types.ListUnknown(itemObjectType()) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := baseConfig(t, tt.items...)
			if tt.mutate != nil {
				tt.mutate(&m)
			}
			s := formSchema(t)
			var resp resource.ValidateConfigResponse
			r := newTestResource(newFakeFormsClient())
			r.ValidateConfig(context.Background(), resource.ValidateConfigRequest{Config: tfsdk.Config{Schema: s, Raw: rawOf(t, m)}}, &resp)
			if tt.wantErr == "" {
				if resp.Diagnostics.HasError() {
					t.Errorf("unexpected error: %v", resp.Diagnostics)
				}
				return
			}
			if !hasSummary(resp.Diagnostics, diag.SeverityError, tt.wantErr) {
				t.Errorf("want error containing %q, got %v", tt.wantErr, resp.Diagnostics)
			}
		})
	}
}

// --- document_title ---

func TestFormResourceDocumentTitleNotReplaced(t *testing.T) {
	ctx := context.Background()
	a, ok := formSchema(t).Attributes["document_title"].(schema.StringAttribute)
	if !ok {
		t.Fatal("document_title is not a string attribute")
	}
	for _, pm := range a.PlanModifiers {
		var resp planmodifier.StringResponse
		req := planmodifier.StringRequest{
			StateValue:  types.StringValue("old"),
			PlanValue:   types.StringValue("new"),
			ConfigValue: types.StringValue("new"),
		}
		pm.PlanModifyString(ctx, req, &resp)
		if resp.RequiresReplace {
			t.Errorf("%T requires replacement on a document_title change", pm)
		}
	}
}

func TestFormResourceReadDocumentTitleDrift(t *testing.T) {
	c := newFakeFormsClient()
	r := newTestResource(c)
	st := mustCreate(t, r, basePlan(t))
	id := decodeState(t, st).ID.ValueString()

	// Renamed by hand in Drive.
	if err := c.RenameFile(context.Background(), id, "renamed"); err != nil {
		t.Fatal(err)
	}
	st2, d := read(t, r, st)
	if d.HasError() {
		t.Fatal(d)
	}
	if got := decodeState(t, st2).DocumentTitle.ValueString(); got != "renamed" {
		t.Errorf("document_title = %q, want renamed", got)
	}
}

func TestDriveScopeHint(t *testing.T) {
	for _, want := range []string{"drive.file", "import", "手で作った既存フォルダ", "共有ドライブ", "https://www.googleapis.com/auth/drive "} {
		if !strings.Contains(driveScopeHint, want) {
			t.Errorf("driveScopeHint does not mention %q", want)
		}
	}
}
