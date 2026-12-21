package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	formsapi "google.golang.org/api/forms/v1"
	gapi "google.golang.org/api/googleapi"

	"github.com/rin2yh/terraform-provider-googleforms/internal/drive"
	"github.com/rin2yh/terraform-provider-googleforms/internal/forms"
)

var (
	_ resource.Resource                   = (*formResource)(nil)
	_ resource.ResourceWithConfigure      = (*formResource)(nil)
	_ resource.ResourceWithValidateConfig = (*formResource)(nil)
	_ resource.ResourceWithImportState    = (*formResource)(nil)
)

// driveScopeHint is shown when Drive cannot see a form's file. It holds
// whether or not the drive scope is already set.
const driveScopeHint = "Drive からフォームのファイルが見えない。既定の drive.file では、このプロバイダが作ったファイルにしか触れない。" +
	"既存のフォームの import、手で作った既存フォルダへの配置、共有ドライブには、" +
	"scopes に https://www.googleapis.com/auth/drive を足す。" +
	"あれば、資格情報の利用者がファイルに触れる権限（共有ドライブならコンテンツ管理者など）を持つか確かめる。"

type formResource struct {
	forms forms.API
	drive drive.API
}

// NewFormResource returns the googleforms_form resource.
func NewFormResource() resource.Resource {
	return &formResource{}
}

func (r *formResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_form"
}

func (r *formResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A Google Form. Items keep their item and question IDs across updates so existing responses stay attached.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "Form ID.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"title": schema.StringAttribute{
				Description: "Form title shown to responders.",
				Required:    true,
			},
			"document_title": schema.StringAttribute{
				Description:   "Drive file name. Changing it renames the file in place.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"description": schema.StringAttribute{
				Description: "Form description.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
			},
			"email_collection_type": schema.StringAttribute{
				Description: "DO_NOT_COLLECT, VERIFIED or RESPONDER_INPUT.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(emailDoNotCollect),
				Validators: []validator.String{
					stringvalidator.OneOf(emailDoNotCollect, "VERIFIED", "RESPONDER_INPUT"),
				},
			},
			"published": schema.BoolAttribute{
				Description: "Whether the form is published.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"accepting_responses": schema.BoolAttribute{
				Description: "Whether the form accepts responses. Must be false when published is false.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"folder_id": schema.StringAttribute{
				Description:   "Drive folder (or shared drive) to move the form into. Omit for the root of My Drive.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"drive_id": schema.StringAttribute{
				Description: "Shared drive ID when the form is in a shared drive.",
				Computed:    true,
			},
			"responder_uri": schema.StringAttribute{
				Description:   "URL for responders.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"edit_uri": schema.StringAttribute{
				Description:   "URL of the form editor.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"items": schema.ListNestedAttribute{
				Description: "Questions and sections, in form order.",
				Required:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"key": schema.StringAttribute{
							Description: "Unique name that identifies the item across applies.",
							Required:    true,
						},
						"type": schema.StringAttribute{
							Description: "short_answer, paragraph, radio, checkbox, dropdown or section.",
							Required:    true,
							Validators: []validator.String{
								stringvalidator.OneOf(
									string(forms.ShortAnswer), string(forms.Paragraph), string(forms.Radio),
									string(forms.Checkbox), string(forms.Dropdown), string(forms.Section),
								),
							},
						},
						"title": schema.StringAttribute{
							Description: "Question text or section heading. Required except for sections.",
							Optional:    true,
							Computed:    true,
							Default:     stringdefault.StaticString(""),
						},
						"description": schema.StringAttribute{
							Description: "Help text.",
							Optional:    true,
							Computed:    true,
							Default:     stringdefault.StaticString(""),
						},
						"required": schema.BoolAttribute{
							Description: "Whether an answer is required. Not allowed on sections.",
							Optional:    true,
							Computed:    true,
							Default:     booldefault.StaticBool(false),
						},
						"options": schema.ListAttribute{
							Description: "Choices. Required for radio, checkbox and dropdown.",
							Optional:    true,
							ElementType: types.StringType,
						},
						"item_id": schema.StringAttribute{
							Description: "Item ID in the form.",
							Computed:    true,
						},
						"question_id": schema.StringAttribute{
							Description: "Question ID that responses refer to. Null for sections.",
							Computed:    true,
						},
					},
				},
			},
		},
	}
}

func (r *formResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*clients)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data",
			fmt.Sprintf("expected *provider.clients, got %T", req.ProviderData))
		return
	}
	r.forms = c.forms
	r.drive = c.drive
}

func (r *formResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg formResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !cfg.FolderID.IsUnknown() && cfg.FolderID.ValueString() == "root" {
		resp.Diagnostics.AddAttributeError(path.Root("folder_id"), "Invalid folder_id",
			`folder_id cannot be "root". Omit folder_id to keep the form in the root of My Drive.`)
	}
	// accepting_responses defaults to true, so a null value counts as true.
	if !cfg.Published.IsNull() && !cfg.Published.IsUnknown() && !cfg.Published.ValueBool() &&
		!cfg.AcceptingResponses.IsUnknown() && (cfg.AcceptingResponses.IsNull() || cfg.AcceptingResponses.ValueBool()) {
		resp.Diagnostics.AddAttributeError(path.Root("accepting_responses"), "Invalid publish settings",
			"An unpublished form cannot accept responses. Set accepting_responses = false when published = false.")
	}

	items, diags := cfg.itemModels(ctx)
	resp.Diagnostics.Append(diags...)
	if diags.HasError() || cfg.Items.IsUnknown() {
		return
	}
	resp.Diagnostics.Append(validateItems(ctx, items)...)
}

// validateItems checks the configured items. Items with unknown values are
// left to apply time.
func validateItems(ctx context.Context, items []formItemModel) diag.Diagnostics {
	var diags diag.Diagnostics
	mitems := make([]forms.Item, 0, len(items))
	for i, it := range items {
		if it.Key.IsUnknown() || it.Type.IsUnknown() || it.Required.IsUnknown() || it.Options.IsUnknown() {
			return diags
		}
		for _, o := range it.Options.Elements() {
			if o.IsUnknown() {
				return diags
			}
		}
		if it.Type.ValueString() != string(forms.Section) && !it.Title.IsUnknown() && it.Title.ValueString() == "" {
			diags.AddAttributeError(path.Root("items").AtListIndex(i).AtName("title"), "Missing title",
				fmt.Sprintf("item %d (key %q): title is required except for sections", i, it.Key.ValueString()))
		}
		mi, d := it.toModel(ctx)
		diags.Append(d...)
		if d.HasError() {
			return diags
		}
		mitems = append(mitems, mi)
	}
	if err := forms.Validate(mitems); err != nil {
		diags.AddAttributeError(path.Root("items"), "Invalid items", err.Error())
	}
	return diags
}

func (r *formResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan formResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	planItems, diags := plan.itemModels(ctx)
	resp.Diagnostics.Append(diags...)
	desired, diags := plan.toModel(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	documentTitle := ""
	if !plan.DocumentTitle.IsUnknown() {
		documentTitle = plan.DocumentTitle.ValueString()
	}
	created, err := r.forms.CreateForm(ctx, desired.Title, documentTitle)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create form", err.Error())
		return
	}
	formID := created.FormId

	// Record the ID at once, so a later failure leaves a tainted resource
	// instead of an orphaned form.
	partial, diags := partialState(ctx, plan, formID)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &partial)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if folder := plan.FolderID; !folder.IsNull() && !folder.IsUnknown() && folder.ValueString() != "" {
		loc, err := r.drive.GetFileLocation(ctx, formID)
		if err != nil {
			resp.Diagnostics.AddError("Failed to read the form's Drive location", err.Error())
			return
		}
		if loc.ParentID != folder.ValueString() {
			if err := r.drive.MoveFile(ctx, formID, loc.ParentID, folder.ValueString()); err != nil {
				resp.Diagnostics.AddError("Failed to move the form", err.Error())
				return
			}
		}
	}

	current, err := forms.FromAPI(created)
	if err != nil {
		resp.Diagnostics.AddError("Failed to read the created form", err.Error())
		return
	}
	reqs, err := forms.Diff(current, desired)
	if err != nil {
		resp.Diagnostics.AddError("Failed to plan form changes", err.Error())
		return
	}
	if len(reqs) > 0 {
		if _, err := r.forms.BatchUpdate(ctx, formID, &formsapi.BatchUpdateFormRequest{Requests: reqs}); err != nil {
			resp.Diagnostics.AddError("Failed to update the form", err.Error())
			return
		}
	}

	if current.LegacyPublish {
		if !desired.Published || !desired.AcceptingResponses {
			resp.Diagnostics.AddError("Cannot change publish settings",
				"The API created a legacy form, whose publish settings cannot be changed.")
			return
		}
	} else if err := r.forms.SetPublishSettings(ctx, formID, desired.Published, desired.AcceptingResponses); err != nil {
		resp.Diagnostics.AddError("Failed to set publish settings", err.Error())
		return
	}

	state := plan
	state.ID = types.StringValue(formID)
	gone, diags := r.refreshState(ctx, &state, keysByPosition(desired.Items), planItems)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if gone {
		resp.Diagnostics.AddError("Form disappeared", fmt.Sprintf("form %s was not found right after creation", formID))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// fetch reads the form and its Drive location. Unlike refreshState, any
// error, including a Drive 403/404, is returned as is.
func (r *formResource) fetch(ctx context.Context, formID string) (forms.Form, drive.FileLocation, error) {
	f, err := r.forms.GetForm(ctx, formID)
	if err != nil {
		return forms.Form{}, drive.FileLocation{}, err
	}
	remote, err := forms.FromAPI(f)
	if err != nil {
		return forms.Form{}, drive.FileLocation{}, err
	}
	loc, err := r.drive.GetFileLocation(ctx, formID)
	if err != nil {
		return forms.Form{}, drive.FileLocation{}, err
	}
	return remote, loc, nil
}

// keyItemsFunc gives keys to the items read from the API.
type keyItemsFunc func(remote []forms.Item) ([]forms.Item, error)

// keysByPosition keys remote items by their position in desired, checking
// that the types match. Use it right after the items were written.
func keysByPosition(desired []forms.Item) keyItemsFunc {
	return func(remote []forms.Item) ([]forms.Item, error) {
		if len(remote) != len(desired) {
			return nil, fmt.Errorf("the form has %d items, want %d", len(remote), len(desired))
		}
		out := make([]forms.Item, len(remote))
		for i, it := range remote {
			if it.Type != desired[i].Type {
				return nil, fmt.Errorf("item %d (key %q) has type %q, want %q", i, desired[i].Key, it.Type, desired[i].Type)
			}
			it.Key = desired[i].Key
			out[i] = it
		}
		return out, nil
	}
}

// keysFromPrior keys remote items with forms.AssignKeys: an item keeps the
// key prior gave its item ID, and an unknown item is keyed by its item ID.
func keysFromPrior(prior []forms.Item) keyItemsFunc {
	return func(remote []forms.Item) ([]forms.Item, error) {
		return forms.AssignKeys(remote, prior), nil
	}
}

// refreshState reads the form and its Drive location and writes them into m.
// keyItems gives the remote items their keys. prior is the items m had before
// (plan or state; see setFromModel). gone is true when the form no longer
// exists or is in the trash; m is then left as it was.
//
// The form's existence is decided by GetForm alone. drive.file cannot see
// forms made with other credentials, so a Drive 403/404 keeps m's folder_id
// and drive_id and adds a warning.
func (r *formResource) refreshState(ctx context.Context, m *formResourceModel, keyItems keyItemsFunc, prior []formItemModel) (gone bool, diags diag.Diagnostics) {
	formID := m.ID.ValueString()
	f, err := r.forms.GetForm(ctx, formID)
	if isNotFound(err) {
		return true, diags
	}
	if err != nil {
		diags.AddError("Failed to read form", err.Error())
		return false, diags
	}
	remote, err := forms.FromAPI(f)
	if err != nil {
		diags.AddError("Failed to read form", err.Error())
		return false, diags
	}
	remote.Items, err = keyItems(remote.Items)
	if err != nil {
		diags.AddError("Unexpected form items", err.Error())
		return false, diags
	}

	loc := drive.FileLocation{}
	if !m.FolderID.IsUnknown() {
		loc.ParentID = m.FolderID.ValueString()
	}
	if !m.DriveID.IsUnknown() {
		loc.DriveID = m.DriveID.ValueString()
	}
	switch got, err := r.drive.GetFileLocation(ctx, formID); {
	case err == nil && got.Trashed:
		diags.AddWarning("Form is in the trash",
			fmt.Sprintf("Form %s is in the Drive trash, so it is treated as deleted.", formID))
		return true, diags
	case err == nil:
		loc = got
	case isNotFound(err) || isForbidden(err):
		diags.AddWarning("Cannot read the form's Drive location", driveScopeHint+"\n\n"+err.Error())
	default:
		diags.AddError("Failed to read the form's Drive location", err.Error())
		return false, diags
	}

	diags.Append(m.setFromModel(ctx, remote, loc, prior)...)
	return false, diags
}

// partialState returns plan with the form ID set and every unknown value
// replaced by null, for saving right after the form is created.
func partialState(ctx context.Context, plan formResourceModel, formID string) (formResourceModel, diag.Diagnostics) {
	s := plan
	s.ID = types.StringValue(formID)
	s.EditURI = types.StringValue(editURI(formID))
	for _, v := range []*types.String{&s.Title, &s.DocumentTitle, &s.Description, &s.EmailCollectionType, &s.FolderID, &s.DriveID, &s.ResponderURI} {
		if v.IsUnknown() {
			*v = types.StringNull()
		}
	}
	for _, v := range []*types.Bool{&s.Published, &s.AcceptingResponses} {
		if v.IsUnknown() {
			*v = types.BoolNull()
		}
	}
	if s.Items.IsUnknown() {
		s.Items = types.ListNull(itemObjectType())
		return s, nil
	}
	items, diags := s.itemModels(ctx)
	if diags.HasError() {
		return s, diags
	}
	for i := range items {
		it := &items[i]
		for _, v := range []*types.String{&it.Key, &it.Type, &it.Title, &it.Description, &it.ItemID, &it.QuestionID} {
			if v.IsUnknown() {
				*v = types.StringNull()
			}
		}
		if it.Required.IsUnknown() {
			it.Required = types.BoolNull()
		}
		if it.Options.IsUnknown() {
			it.Options = types.ListNull(types.StringType)
		}
	}
	if items == nil {
		return s, diags
	}
	list, d := types.ListValueFrom(ctx, itemObjectType(), items)
	diags.Append(d...)
	s.Items = list
	return s, diags
}

func (r *formResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state formResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	prior, diags := state.itemModels(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	priorItems := make([]forms.Item, 0, len(prior))
	for _, p := range prior {
		mi, d := p.toModel(ctx)
		resp.Diagnostics.Append(d...)
		priorItems = append(priorItems, mi)
	}
	if resp.Diagnostics.HasError() {
		return
	}

	gone, diags := r.refreshState(ctx, &state, keysFromPrior(priorItems), prior)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if gone {
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *formResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state formResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	formID := state.ID.ValueString()

	err := r.drive.TrashFile(ctx, formID)
	if err == nil {
		return
	}
	if !isNotFound(err) {
		resp.Diagnostics.AddError("Failed to trash form", err.Error())
		return
	}
	// Drive says 404: either the form is gone or Drive cannot see it.
	_, getErr := r.forms.GetForm(ctx, formID)
	switch {
	case isNotFound(getErr):
		resp.Diagnostics.AddWarning("Form already gone",
			fmt.Sprintf("Form %s was not found, so it is treated as deleted. If it still exists, access to it may have been lost.", formID))
	case getErr != nil:
		resp.Diagnostics.AddError("Failed to trash form", errors.Join(err, getErr).Error())
	default:
		resp.Diagnostics.AddError("Cannot trash form",
			fmt.Sprintf("Form %s exists, but it cannot be moved to the trash. %s\n\n%s", formID, driveScopeHint, err))
	}
}

func (r *formResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// isNotFound reports whether err is a 404 response from a Google API.
func isNotFound(err error) bool {
	apiErr, ok := errors.AsType[*gapi.Error](err)
	return ok && apiErr.Code == http.StatusNotFound
}

// isForbidden reports whether err is a 403 response from a Google API.
func isForbidden(err error) bool {
	apiErr, ok := errors.AsType[*gapi.Error](err)
	return ok && apiErr.Code == http.StatusForbidden
}
