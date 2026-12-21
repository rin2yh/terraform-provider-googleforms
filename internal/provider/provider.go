// Package provider implements the googleforms Terraform provider.
package provider

import (
	"context"
	"os"

	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/rin2yh/terraform-provider-googleforms/internal/auth"
)

var _ provider.Provider = (*googleFormsProvider)(nil)

// credentialsEnv names the environment variable read when the credentials
// attribute is not set. It takes the same value as the attribute: a path to a
// credentials JSON file, or the JSON content itself.
const credentialsEnv = "GOOGLEFORMS_CREDENTIALS"

type googleFormsProvider struct {
	version string
	// newClients builds the API clients. Tests replace it to avoid real auth.
	newClients func(ctx context.Context, cfg auth.Config) (*clients, error)
}

type providerModel struct {
	Credentials     types.String `tfsdk:"credentials"`
	ImpersonateUser types.String `tfsdk:"impersonate_user"`
	Scopes          types.List   `tfsdk:"scopes"`
}

// New returns a constructor for the provider.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &googleFormsProvider{version: version, newClients: newClients}
	}
}

func (p *googleFormsProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "googleforms"
	resp.Version = p.version
}

func (p *googleFormsProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages Google Forms.",
		Attributes: map[string]schema.Attribute{
			"credentials": schema.StringAttribute{
				Description: "Path to a Google credentials JSON file, or the JSON content itself. " +
					"When omitted, the " + credentialsEnv + " environment variable is read with the same meaning, " +
					"and when that is empty too, Application Default Credentials are used.",
				Optional:  true,
				Sensitive: true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"impersonate_user": schema.StringAttribute{
				Description: "Email of the user to act as through domain-wide delegation. " +
					"Requires service account key credentials.",
				Optional: true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"scopes": schema.ListAttribute{
				Description: "OAuth scopes to request. Defaults to [\"" + auth.ScopeDriveFile + "\"], " +
					"which reaches only the files the provider created. " +
					"Add \"" + auth.ScopeDrive + "\" to import existing forms, to place forms in folders created by hand, " +
					"or to use shared drives.",
				Optional:    true,
				ElementType: types.StringType,
				Validators: []validator.List{
					listvalidator.SizeAtLeast(1),
					listvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
		},
	}
}

func (p *googleFormsProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var data providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if data.Credentials.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("credentials"), "Unknown credentials",
			"The provider cannot be configured while credentials is unknown. Set it to a known value.")
	}
	if data.ImpersonateUser.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("impersonate_user"), "Unknown impersonate_user",
			"The provider cannot be configured while impersonate_user is unknown. Set it to a known value.")
	}
	if data.Scopes.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("scopes"), "Unknown scopes",
			"The provider cannot be configured while scopes is unknown. Set it to a known value.")
	}
	if resp.Diagnostics.HasError() {
		return
	}

	credentials := data.Credentials.ValueString()
	if credentials == "" {
		credentials = os.Getenv(credentialsEnv)
	}
	cfg := auth.Config{
		Credentials:     credentials,
		ImpersonateUser: data.ImpersonateUser.ValueString(),
	}
	if !data.Scopes.IsNull() {
		resp.Diagnostics.Append(data.Scopes.ElementsAs(ctx, &cfg.Scopes, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	c, err := p.newClients(ctx, cfg)
	if err != nil {
		resp.Diagnostics.AddError("Failed to configure the Google API client", err.Error())
		return
	}
	resp.ResourceData = c
	resp.DataSourceData = c
}

func (p *googleFormsProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewFormResource,
	}
}

func (p *googleFormsProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return nil
}
