package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/rin2yh/terraform-provider-googleforms/internal/googleapi"
	"github.com/rin2yh/terraform-provider-googleforms/internal/model"
)

// emailDoNotCollect is the default email_collection_type.
const emailDoNotCollect = "DO_NOT_COLLECT"

// formResourceModel is the Terraform data of googleforms_form.
type formResourceModel struct {
	ID                  types.String `tfsdk:"id"`
	Title               types.String `tfsdk:"title"`
	DocumentTitle       types.String `tfsdk:"document_title"`
	Description         types.String `tfsdk:"description"`
	EmailCollectionType types.String `tfsdk:"email_collection_type"`
	Published           types.Bool   `tfsdk:"published"`
	AcceptingResponses  types.Bool   `tfsdk:"accepting_responses"`
	FolderID            types.String `tfsdk:"folder_id"`
	DriveID             types.String `tfsdk:"drive_id"`
	ResponderURI        types.String `tfsdk:"responder_uri"`
	EditURI             types.String `tfsdk:"edit_uri"`
	Items               types.List   `tfsdk:"items"`
}

// formItemModel is one element of items.
type formItemModel struct {
	Key         types.String `tfsdk:"key"`
	Type        types.String `tfsdk:"type"`
	Title       types.String `tfsdk:"title"`
	Description types.String `tfsdk:"description"`
	Required    types.Bool   `tfsdk:"required"`
	Options     types.List   `tfsdk:"options"`
	ItemID      types.String `tfsdk:"item_id"`
	QuestionID  types.String `tfsdk:"question_id"`
}

// itemAttrTypes is the object type of an items element.
var itemAttrTypes = map[string]attr.Type{
	"key":         types.StringType,
	"type":        types.StringType,
	"title":       types.StringType,
	"description": types.StringType,
	"required":    types.BoolType,
	"options":     types.ListType{ElemType: types.StringType},
	"item_id":     types.StringType,
	"question_id": types.StringType,
}

func itemObjectType() types.ObjectType {
	return types.ObjectType{AttrTypes: itemAttrTypes}
}

func editURI(formID string) string {
	return "https://docs.google.com/forms/d/" + formID + "/edit"
}

// itemModels returns the elements of items. A null or unknown list gives nil.
func (m formResourceModel) itemModels(ctx context.Context) ([]formItemModel, diag.Diagnostics) {
	if m.Items.IsNull() || m.Items.IsUnknown() {
		return nil, nil
	}
	var items []formItemModel
	diags := m.Items.ElementsAs(ctx, &items, false)
	return items, diags
}

// toModel converts the Terraform data into a model.Form. Unknown values
// become zero values.
func (m formResourceModel) toModel(ctx context.Context) (model.Form, diag.Diagnostics) {
	f := model.Form{
		ID:                  m.ID.ValueString(),
		Title:               m.Title.ValueString(),
		Description:         m.Description.ValueString(),
		DocumentTitle:       m.DocumentTitle.ValueString(),
		EmailCollectionType: m.EmailCollectionType.ValueString(),
		ResponderURI:        m.ResponderURI.ValueString(),
		Published:           m.Published.ValueBool(),
		AcceptingResponses:  m.AcceptingResponses.ValueBool(),
	}
	items, diags := m.itemModels(ctx)
	if diags.HasError() {
		return model.Form{}, diags
	}
	for _, it := range items {
		mi, d := it.toModel(ctx)
		diags.Append(d...)
		if d.HasError() {
			return model.Form{}, diags
		}
		f.Items = append(f.Items, mi)
	}
	return f, diags
}

func (it formItemModel) toModel(ctx context.Context) (model.Item, diag.Diagnostics) {
	out := model.Item{
		Key:         it.Key.ValueString(),
		ItemID:      it.ItemID.ValueString(),
		QuestionID:  it.QuestionID.ValueString(),
		Type:        model.ItemType(it.Type.ValueString()),
		Title:       it.Title.ValueString(),
		Description: it.Description.ValueString(),
		Required:    it.Required.ValueBool(),
	}
	var diags diag.Diagnostics
	if !it.Options.IsNull() && !it.Options.IsUnknown() {
		diags = it.Options.ElementsAs(ctx, &out.Options, false)
	}
	return out, diags
}

// setFromModel overwrites m with the remote form f placed at loc. prior holds
// the items m had before (from the plan or the state); it decides whether an
// item without options is stored as null or as an empty list, so that the
// result matches what the configuration says.
//
// Legacy forms have no accepting-responses flag in the API, so m keeps its
// current accepting_responses for them.
func (m *formResourceModel) setFromModel(ctx context.Context, f model.Form, loc googleapi.FileLocation, prior []formItemModel) diag.Diagnostics {
	m.ID = types.StringValue(f.ID)
	m.Title = types.StringValue(f.Title)
	m.DocumentTitle = types.StringValue(f.DocumentTitle)
	m.Description = types.StringValue(f.Description)
	email := f.EmailCollectionType
	if email == "" || email == "EMAIL_COLLECTION_TYPE_UNSPECIFIED" {
		email = emailDoNotCollect
	}
	m.EmailCollectionType = types.StringValue(email)
	m.Published = types.BoolValue(f.Published)
	if f.LegacyPublish {
		if m.AcceptingResponses.IsNull() || m.AcceptingResponses.IsUnknown() {
			m.AcceptingResponses = types.BoolValue(true)
		}
	} else {
		m.AcceptingResponses = types.BoolValue(f.AcceptingResponses)
	}
	m.FolderID = stringOrNull(loc.ParentID)
	m.DriveID = stringOrNull(loc.DriveID)
	m.ResponderURI = stringOrNull(f.ResponderURI)
	m.EditURI = types.StringValue(editURI(f.ID))

	items, diags := itemsToList(ctx, f.Items, prior)
	m.Items = items
	return diags
}

// itemsToList converts model items into the items list. See setFromModel for
// prior.
func itemsToList(ctx context.Context, items []model.Item, prior []formItemModel) (types.List, diag.Diagnostics) {
	emptyOpts := make(map[string]bool, len(prior))
	for _, p := range prior {
		if !p.Options.IsNull() && !p.Options.IsUnknown() {
			emptyOpts[p.Key.ValueString()] = true
		}
	}
	var diags diag.Diagnostics
	elems := make([]formItemModel, 0, len(items))
	for _, it := range items {
		opts := types.ListNull(types.StringType)
		if len(it.Options) > 0 || emptyOpts[it.Key] {
			o := it.Options
			if o == nil {
				o = []string{}
			}
			var d diag.Diagnostics
			opts, d = types.ListValueFrom(ctx, types.StringType, o)
			diags.Append(d...)
		}
		elems = append(elems, formItemModel{
			Key:         types.StringValue(it.Key),
			Type:        types.StringValue(string(it.Type)),
			Title:       types.StringValue(it.Title),
			Description: types.StringValue(it.Description),
			Required:    types.BoolValue(it.Required),
			Options:     opts,
			ItemID:      stringOrNull(it.ItemID),
			QuestionID:  stringOrNull(it.QuestionID),
		})
	}
	list, d := types.ListValueFrom(ctx, itemObjectType(), elems)
	diags.Append(d...)
	return list, diags
}

func stringOrNull(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}
