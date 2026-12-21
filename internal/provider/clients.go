package provider

import (
	"context"

	"google.golang.org/api/option"

	"github.com/rin2yh/terraform-provider-googleforms/internal/auth"
	"github.com/rin2yh/terraform-provider-googleforms/internal/drive"
	"github.com/rin2yh/terraform-provider-googleforms/internal/forms"
)

// clients bundles the Google API clients that Configure builds and hands to
// the resources as provider data.
type clients struct {
	forms forms.API
	drive drive.API
}

// newClients builds the Google API clients from cfg.
func newClients(ctx context.Context, cfg auth.Config) (*clients, error) {
	return newClientsWithOptions(ctx, cfg)
}

// newClientsWithOptions builds the Google API clients from cfg. extra options
// are added after the authentication options, so tests can point the clients
// at a fake server.
//
// The clients outlive ctx: Terraform cancels the ConfigureProvider context as
// soon as that call returns, and the clients are used afterwards.
func newClientsWithOptions(ctx context.Context, cfg auth.Config, extra ...option.ClientOption) (*clients, error) {
	ctx = context.WithoutCancel(ctx)
	creds, err := auth.Resolve(ctx, cfg)
	if err != nil {
		return nil, err
	}
	opts := append(creds.ClientOptions(), extra...)
	f, err := forms.NewClient(ctx, opts...)
	if err != nil {
		return nil, err
	}
	d, err := drive.NewClient(ctx, creds.Scopes, opts...)
	if err != nil {
		return nil, err
	}
	return &clients{forms: f, drive: d}, nil
}
