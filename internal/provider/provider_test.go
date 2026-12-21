package provider

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/rin2yh/terraform-provider-googleforms/internal/auth"
)

func providerSchema(t *testing.T, p provider.Provider) provider.SchemaResponse {
	t.Helper()
	var resp provider.SchemaResponse
	p.Schema(context.Background(), provider.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Schema() diagnostics: %v", resp.Diagnostics)
	}
	return resp
}

func TestProviderSchema(t *testing.T) {
	ctx := context.Background()
	resp := providerSchema(t, New("test")())

	if diags := resp.Schema.ValidateImplementation(ctx); diags.HasError() {
		t.Fatalf("ValidateImplementation() diagnostics: %v", diags)
	}

	attrs := resp.Schema.GetAttributes()
	type flags struct{ Optional, Required, Sensitive bool }
	got := map[string]flags{}
	for name, a := range attrs {
		got[name] = flags{Optional: a.IsOptional(), Required: a.IsRequired(), Sensitive: a.IsSensitive()}
	}
	want := map[string]flags{
		"credentials":      {Optional: true, Sensitive: true},
		"impersonate_user": {Optional: true},
		"scopes":           {Optional: true},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("attributes mismatch (-want +got):\n%s", diff)
	}

	if typ := attrs["scopes"].GetType(); !typ.TerraformType(ctx).Is(tftypes.List{ElementType: tftypes.String}) {
		t.Errorf("scopes type = %v, want list(string)", typ)
	}
}

func TestProviderMetadata(t *testing.T) {
	var resp provider.MetadataResponse
	New("1.2.3")().Metadata(context.Background(), provider.MetadataRequest{}, &resp)
	if resp.TypeName != "googleforms" || resp.Version != "1.2.3" {
		t.Errorf("Metadata() = %q %q, want googleforms 1.2.3", resp.TypeName, resp.Version)
	}
}

func TestProviderResources(t *testing.T) {
	ctx := context.Background()
	p := New("test")()
	for _, newResource := range p.Resources(ctx) {
		var resp resource.MetadataResponse
		newResource().Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "googleforms"}, &resp)
		if resp.TypeName != "googleforms_form" {
			t.Errorf("resource type = %q, want googleforms_form", resp.TypeName)
		}
	}
}

func TestProviderConfigure(t *testing.T) {
	ctx := context.Background()
	stringList := tftypes.List{ElementType: tftypes.String}
	objType := tftypes.Object{AttributeTypes: map[string]tftypes.Type{
		"credentials":      tftypes.String,
		"impersonate_user": tftypes.String,
		"scopes":           stringList,
	}}
	config := func(credentials, impersonate, scopes tftypes.Value) tftypes.Value {
		return tftypes.NewValue(objType, map[string]tftypes.Value{
			"credentials":      credentials,
			"impersonate_user": impersonate,
			"scopes":           scopes,
		})
	}
	nullString := tftypes.NewValue(tftypes.String, nil)
	nullList := tftypes.NewValue(stringList, nil)

	tests := []struct {
		name      string
		raw       tftypes.Value
		envCreds  string // GOOGLEFORMS_CREDENTIALS
		clientErr error
		wantCfg   *auth.Config
		wantErr   bool
	}{
		{
			name:    "all null",
			raw:     config(nullString, nullString, nullList),
			wantCfg: &auth.Config{},
		},
		{
			name: "all set",
			raw: config(
				tftypes.NewValue(tftypes.String, "/path/key.json"),
				tftypes.NewValue(tftypes.String, "user@example.com"),
				tftypes.NewValue(stringList, []tftypes.Value{
					tftypes.NewValue(tftypes.String, auth.ScopeFormsBody),
					tftypes.NewValue(tftypes.String, auth.ScopeDrive),
				}),
			),
			wantCfg: &auth.Config{
				Credentials:     "/path/key.json",
				ImpersonateUser: "user@example.com",
				Scopes:          []string{auth.ScopeFormsBody, auth.ScopeDrive},
			},
		},
		{
			name:     "credentials from the environment",
			raw:      config(nullString, nullString, nullList),
			envCreds: "/env/key.json",
			wantCfg:  &auth.Config{Credentials: "/env/key.json"},
		},
		{
			name:     "credentials attribute over the environment",
			raw:      config(tftypes.NewValue(tftypes.String, "/path/key.json"), nullString, nullList),
			envCreds: "/env/key.json",
			wantCfg:  &auth.Config{Credentials: "/path/key.json"},
		},
		{
			name:    "unknown credentials",
			raw:     config(tftypes.NewValue(tftypes.String, tftypes.UnknownValue), nullString, nullList),
			wantErr: true,
		},
		{
			name:    "unknown scopes",
			raw:     config(nullString, nullString, tftypes.NewValue(stringList, tftypes.UnknownValue)),
			wantErr: true,
		},
		{
			name:      "client error",
			raw:       config(nullString, nullString, nullList),
			clientErr: errors.New("no credentials"),
			wantCfg:   &auth.Config{},
			wantErr:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(credentialsEnv, tt.envCreds)
			var gotCfg *auth.Config
			built := &clients{}
			p := &googleFormsProvider{
				version: "test",
				newClients: func(_ context.Context, cfg auth.Config) (*clients, error) {
					gotCfg = &cfg
					if tt.clientErr != nil {
						return nil, tt.clientErr
					}
					return built, nil
				},
			}
			req := provider.ConfigureRequest{
				Config: tfsdk.Config{Schema: providerSchema(t, p).Schema, Raw: tt.raw},
			}
			var resp provider.ConfigureResponse
			p.Configure(ctx, req, &resp)

			if got := resp.Diagnostics.HasError(); got != tt.wantErr {
				t.Fatalf("HasError() = %v, want %v: %v", got, tt.wantErr, resp.Diagnostics)
			}
			if diff := cmp.Diff(tt.wantCfg, gotCfg); diff != "" {
				t.Errorf("config passed to newClients mismatch (-want +got):\n%s", diff)
			}
			if tt.wantErr {
				if resp.ResourceData != nil {
					t.Errorf("ResourceData = %v, want nil", resp.ResourceData)
				}
				return
			}
			if resp.ResourceData != built || resp.DataSourceData != built {
				t.Errorf("ResourceData/DataSourceData were not set to the clients")
			}
		})
	}
}
