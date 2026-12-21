package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"google.golang.org/api/forms/v1"

	"github.com/rin2yh/terraform-provider-googleforms/internal/formdiff"
	"github.com/rin2yh/terraform-provider-googleforms/internal/model"
)

var (
	_ resource.Resource               = (*formResource)(nil)
	_ resource.ResourceWithModifyPlan = (*formResource)(nil)
)

// ModifyPlan plans item_id and question_id. An item keeps its IDs when the
// state has an item with the same key and type; otherwise the API will assign
// new ones, so they are unknown. Sections never have a question ID.
func (r *formResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return // destroy
	}
	var plan formResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || plan.Items.IsUnknown() || plan.Items.IsNull() {
		return
	}
	planItems, diags := plan.itemModels(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	var prior []model.Item
	if !req.State.Raw.IsNull() {
		var state formResourceModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		stateItems, diags := state.itemModels(ctx)
		resp.Diagnostics.Append(diags...)
		prior, diags = toModelItems(ctx, stateItems)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	resp.Diagnostics.Append(planItemIDs(ctx, planItems, prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	list, diags := types.ListValueFrom(ctx, itemObjectType(), planItems)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("items"), list)...)
}

// planItemIDs sets item_id and question_id of items in place, carrying them
// over from prior through formdiff.CarryIDs.
func planItemIDs(ctx context.Context, items []formItemModel, prior []model.Item) diag.Diagnostics {
	var diags diag.Diagnostics
	desired := make([]model.Item, len(items))
	for i, it := range items {
		mi, d := it.toModel(ctx)
		diags.Append(d...)
		desired[i] = mi
	}
	if diags.HasError() {
		return diags
	}
	carried := formdiff.CarryIDs(desired, prior)
	for i := range items {
		it := &items[i]
		if it.Key.IsUnknown() || it.Type.IsUnknown() {
			// The match cannot be decided until apply.
			it.ItemID, it.QuestionID = types.StringUnknown(), types.StringUnknown()
			continue
		}
		c := carried[i]
		it.ItemID = knownOrUnknown(c.ItemID)
		if c.Type == model.Section {
			it.QuestionID = types.StringNull()
		} else {
			it.QuestionID = knownOrUnknown(c.QuestionID)
		}
	}
	return diags
}

func knownOrUnknown(s string) types.String {
	if s == "" {
		return types.StringUnknown()
	}
	return types.StringValue(s)
}

// Update diffs the latest remote form against the plan, applies the changes
// in one revision-checked batchUpdate, renames and moves the Drive file, sets
// the publish state and reads the form back.
func (r *formResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state formResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	planItems, diags := plan.itemModels(ctx)
	resp.Diagnostics.Append(diags...)
	desired, diags := plan.toModel(ctx)
	resp.Diagnostics.Append(diags...)
	stateItems, diags := state.itemModels(ctx)
	resp.Diagnostics.Append(diags...)
	prior, diags := toModelItems(ctx, stateItems)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	formID := state.ID.ValueString()

	f, err := r.client.GetForm(ctx, formID)
	if err != nil {
		resp.Diagnostics.AddError("Failed to read form", err.Error())
		return
	}
	current, err := formdiff.FromAPI(f)
	if err != nil {
		resp.Diagnostics.AddError("Failed to read form", err.Error())
		return
	}
	current.Items = formdiff.AssignKeys(current.Items, prior)
	if current.EmailCollectionType == "" || current.EmailCollectionType == "EMAIL_COLLECTION_TYPE_UNSPECIFIED" {
		current.EmailCollectionType = emailDoNotCollect
	}

	// Legacy forms are published and accepting; the API cannot change that.
	// Check before writing anything so a refused plan leaves the form as is.
	if current.LegacyPublish && (!desired.Published || !desired.AcceptingResponses) {
		resp.Diagnostics.AddError("Cannot change publish settings",
			"This is a legacy form, whose publish settings cannot be changed through the API.")
		return
	}

	reqs, err := formdiff.Diff(current, desired)
	if err != nil {
		resp.Diagnostics.AddError("Failed to plan form changes", err.Error())
		return
	}

	if len(reqs) > 0 {
		_, err := r.client.BatchUpdate(ctx, formID, &forms.BatchUpdateFormRequest{
			Requests: reqs,
			// Fail rather than overwrite edits made since GetForm.
			WriteControl: &forms.WriteControl{RequiredRevisionId: current.RevisionID},
		})
		if err != nil {
			resp.Diagnostics.AddError("Failed to update the form", err.Error())
			return
		}
	}

	// The items are written now. If a later step fails, still save the form
	// as it is: on error the framework keeps the old state, which would lose
	// the IDs of new items and make the next apply recreate them.
	diags = r.moveAndPublish(ctx, formID, plan, state, current, desired)
	newState := plan
	newState.ID = state.ID
	gone, refreshDiags := r.refreshState(ctx, &newState, keysByPosition(desired.Items), planItems)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(refreshDiags...)
	if refreshDiags.HasError() {
		return
	}
	if gone {
		resp.Diagnostics.AddError("Form disappeared",
			fmt.Sprintf("Form %s was deleted or trashed while it was being updated.", formID))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &newState)...)
}

// moveAndPublish renames the form's Drive file, moves it into the planned
// folder and sets the planned publish state, skipping whichever is already as
// planned.
func (r *formResource) moveAndPublish(ctx context.Context, formID string, plan, state formResourceModel, current, desired model.Form) diag.Diagnostics {
	var diags diag.Diagnostics
	// The document title is the Drive file name, which batchUpdate cannot
	// change. Rename after batchUpdate: a rename may advance the form's
	// revision and break batchUpdate's revision check.
	if title := plan.DocumentTitle; !title.IsNull() && !title.IsUnknown() && title.ValueString() != "" &&
		title.ValueString() != current.DocumentTitle {
		if err := r.client.RenameFile(ctx, formID, title.ValueString()); err != nil {
			diags.AddError("Failed to rename the form", err.Error())
			return diags
		}
	}
	// Only touch Drive when folder_id changes: drive.file cannot see forms
	// created elsewhere, so reading the location on every update would block
	// updates of imported forms.
	if folder := plan.FolderID; !folder.IsNull() && !folder.IsUnknown() && folder.ValueString() != "" &&
		!folder.Equal(state.FolderID) {
		loc, err := r.client.GetFileLocation(ctx, formID)
		if err != nil {
			diags.AddError("Failed to read the form's Drive location", err.Error())
			return diags
		}
		if loc.ParentID != folder.ValueString() {
			if err := r.client.MoveFile(ctx, formID, loc.ParentID, folder.ValueString()); err != nil {
				diags.AddError("Failed to move the form", err.Error())
				return diags
			}
		}
	}
	if !current.LegacyPublish &&
		(current.Published != desired.Published || current.AcceptingResponses != desired.AcceptingResponses) {
		if err := r.client.SetPublishSettings(ctx, formID, desired.Published, desired.AcceptingResponses); err != nil {
			diags.AddError("Failed to set publish settings", err.Error())
		}
	}
	return diags
}

func toModelItems(ctx context.Context, items []formItemModel) ([]model.Item, diag.Diagnostics) {
	var diags diag.Diagnostics
	out := make([]model.Item, 0, len(items))
	for _, it := range items {
		mi, d := it.toModel(ctx)
		diags.Append(d...)
		out = append(out, mi)
	}
	return out, diags
}
