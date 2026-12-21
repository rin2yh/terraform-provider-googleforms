// Package forms holds everything about Google Forms: the Forms API client,
// the provider-internal representation of a form (Form, Item), the conversion
// between the two, and the batchUpdate requests that reconcile a form with
// the desired one.
package forms

import (
	"context"
	"fmt"

	formsapi "google.golang.org/api/forms/v1"
	"google.golang.org/api/option"
)

// API is the set of Forms API operations the provider needs.
type API interface {
	GetForm(ctx context.Context, formID string) (*formsapi.Form, error)
	CreateForm(ctx context.Context, title, documentTitle string) (*formsapi.Form, error)
	BatchUpdate(ctx context.Context, formID string, req *formsapi.BatchUpdateFormRequest) (*formsapi.BatchUpdateFormResponse, error)
	SetPublishSettings(ctx context.Context, formID string, published, acceptingResponses bool) error
}

// Client calls the Forms API.
type Client struct {
	svc *formsapi.Service
}

var _ API = (*Client)(nil)

// NewClient builds a Client.
func NewClient(ctx context.Context, opts ...option.ClientOption) (*Client, error) {
	svc, err := formsapi.NewService(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("create forms service: %w", err)
	}
	return &Client{svc: svc}, nil
}

// GetForm returns the form.
func (c *Client) GetForm(ctx context.Context, formID string) (*formsapi.Form, error) {
	return c.svc.Forms.Get(formID).Context(ctx).Do()
}

// CreateForm creates a form. An empty documentTitle leaves the file name to
// the API.
func (c *Client) CreateForm(ctx context.Context, title, documentTitle string) (*formsapi.Form, error) {
	info := &formsapi.Info{Title: title}
	if documentTitle != "" {
		info.DocumentTitle = documentTitle
	}
	return c.svc.Forms.Create(&formsapi.Form{Info: info}).Context(ctx).Do()
}

// BatchUpdate applies req to the form.
func (c *Client) BatchUpdate(ctx context.Context, formID string, req *formsapi.BatchUpdateFormRequest) (*formsapi.BatchUpdateFormResponse, error) {
	return c.svc.Forms.BatchUpdate(formID, req).Context(ctx).Do()
}

// SetPublishSettings sets whether the form is published and accepts
// responses.
func (c *Client) SetPublishSettings(ctx context.Context, formID string, published, acceptingResponses bool) error {
	req := &formsapi.SetPublishSettingsRequest{
		PublishSettings: &formsapi.PublishSettings{
			PublishState: &formsapi.PublishState{
				IsPublished:          published,
				IsAcceptingResponses: acceptingResponses,
				// The API requires both fields, so send them even when false.
				ForceSendFields: []string{"IsPublished", "IsAcceptingResponses"},
			},
		},
		UpdateMask: "publishState",
	}
	_, err := c.svc.Forms.SetPublishSettings(formID, req).Context(ctx).Do()
	return err
}
