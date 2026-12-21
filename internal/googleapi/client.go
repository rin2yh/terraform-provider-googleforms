// Package googleapi wraps the Google Forms and Drive APIs used by the provider.
package googleapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/forms/v1"
	gapi "google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

// Config holds the settings used to build a Client.
type Config struct {
	// Credentials is a path to a credentials file or the JSON content itself.
	Credentials     string
	ImpersonateUser string
	Scopes          []string
}

// OAuth scopes used by the provider.
const (
	ScopeFormsBody = "https://www.googleapis.com/auth/forms.body"
	ScopeDriveFile = "https://www.googleapis.com/auth/drive.file"
	ScopeDrive     = "https://www.googleapis.com/auth/drive"
)

// DefaultScopes are requested when the provider configuration sets no scopes.
// They follow least privilege: drive.file only reaches files the provider
// created. Do not modify it; callers that need to change the list must copy it
// first.
var DefaultScopes = []string{ScopeFormsBody, ScopeDriveFile}

// FileLocation は Drive 上の置き場所。
type FileLocation struct {
	ParentID string // parents[0]
	DriveID  string // 共有ドライブ ID。My Drive なら ""
	Trashed  bool
}

// Client is the set of Google API operations the provider needs.
type Client interface {
	GetForm(ctx context.Context, formID string) (*forms.Form, error)
	CreateForm(ctx context.Context, title, documentTitle string) (*forms.Form, error)
	BatchUpdate(ctx context.Context, formID string, req *forms.BatchUpdateFormRequest) (*forms.BatchUpdateFormResponse, error)
	SetPublishSettings(ctx context.Context, formID string, published, acceptingResponses bool) error
	TrashForm(ctx context.Context, formID string) error
	GetFileLocation(ctx context.Context, fileID string) (FileLocation, error)
	MoveFile(ctx context.Context, fileID, fromParentID, toParentID string) error
	RenameFile(ctx context.Context, fileID, name string) error
}

type client struct {
	forms  *forms.Service
	drive  *drive.Service
	scopes []string
}

var _ Client = (*client)(nil)

// New builds a Client from cfg. The returned client outlives ctx: ctx is used
// only while building it, and its cancellation does not reach later API calls.
func New(ctx context.Context, cfg Config) (Client, error) {
	return newFromConfig(ctx, cfg)
}

// newFromConfig builds a client from cfg. extra options are added after the
// authentication options, so tests can point the client at a fake server.
func newFromConfig(ctx context.Context, cfg Config, extra ...option.ClientOption) (*client, error) {
	// The token source and the HTTP clients keep the context they are built
	// with and use it for every later token request. Terraform cancels the
	// ConfigureProvider context as soon as that call returns, so detach from
	// its cancellation (its values are kept).
	ctx = context.WithoutCancel(ctx)
	scopes := resolveScopes(cfg.Scopes)
	ts, credJSON, err := tokenSource(ctx, cfg.Credentials, cfg.ImpersonateUser, scopes)
	if err != nil {
		return nil, err
	}
	opts := append(authOptions(ts, quotaProjectID(credJSON)), extra...)
	return newClient(ctx, scopes, opts...)
}

func newClient(ctx context.Context, scopes []string, opts ...option.ClientOption) (*client, error) {
	fs, err := forms.NewService(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("create forms service: %w", err)
	}
	ds, err := drive.NewService(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("create drive service: %w", err)
	}
	return &client{forms: fs, drive: ds, scopes: scopes}, nil
}

func (c *client) GetForm(ctx context.Context, formID string) (*forms.Form, error) {
	return c.forms.Forms.Get(formID).Context(ctx).Do()
}

func (c *client) CreateForm(ctx context.Context, title, documentTitle string) (*forms.Form, error) {
	info := &forms.Info{Title: title}
	if documentTitle != "" {
		info.DocumentTitle = documentTitle
	}
	return c.forms.Forms.Create(&forms.Form{Info: info}).Context(ctx).Do()
}

func (c *client) BatchUpdate(ctx context.Context, formID string, req *forms.BatchUpdateFormRequest) (*forms.BatchUpdateFormResponse, error) {
	return c.forms.Forms.BatchUpdate(formID, req).Context(ctx).Do()
}

func (c *client) SetPublishSettings(ctx context.Context, formID string, published, acceptingResponses bool) error {
	req := &forms.SetPublishSettingsRequest{
		PublishSettings: &forms.PublishSettings{
			PublishState: &forms.PublishState{
				IsPublished:          published,
				IsAcceptingResponses: acceptingResponses,
				// The API requires both fields, so send them even when false.
				ForceSendFields: []string{"IsPublished", "IsAcceptingResponses"},
			},
		},
		UpdateMask: "publishState",
	}
	_, err := c.forms.Forms.SetPublishSettings(formID, req).Context(ctx).Do()
	return err
}

func (c *client) TrashForm(ctx context.Context, formID string) error {
	_, err := c.drive.Files.Update(formID, &drive.File{Trashed: true}).
		SupportsAllDrives(true).
		Context(ctx).
		Do()
	return wrapDriveError(err, c.scopes)
}

func (c *client) GetFileLocation(ctx context.Context, fileID string) (FileLocation, error) {
	f, err := c.drive.Files.Get(fileID).
		SupportsAllDrives(true).
		Fields("parents", "driveId", "trashed").
		Context(ctx).
		Do()
	if err != nil {
		return FileLocation{}, wrapDriveError(err, c.scopes)
	}
	loc := FileLocation{DriveID: f.DriveId, Trashed: f.Trashed}
	if len(f.Parents) > 0 {
		loc.ParentID = f.Parents[0]
	}
	return loc, nil
}

func (c *client) MoveFile(ctx context.Context, fileID, fromParentID, toParentID string) error {
	_, err := c.drive.Files.Update(fileID, &drive.File{}).
		AddParents(toParentID).
		RemoveParents(fromParentID).
		SupportsAllDrives(true).
		Context(ctx).
		Do()
	return wrapDriveError(err, c.scopes)
}

func (c *client) RenameFile(ctx context.Context, fileID, name string) error {
	_, err := c.drive.Files.Update(fileID, &drive.File{Name: name}).
		SupportsAllDrives(true).
		Fields("id").
		Context(ctx).
		Do()
	return wrapDriveError(err, c.scopes)
}

// wrapDriveError adds a hint to a Drive 403 or 404 error when the client
// lacks the full drive scope, since drive.file cannot see files the provider
// did not create. The original error stays reachable through errors.As.
func wrapDriveError(err error, scopes []string) error {
	if err == nil || slices.Contains(scopes, ScopeDrive) {
		return err
	}
	apiErr, ok := errors.AsType[*gapi.Error](err)
	if !ok || (apiErr.Code != http.StatusForbidden && apiErr.Code != http.StatusNotFound) {
		return err
	}
	return fmt.Errorf("%w; add %q to the provider's scopes: moving a form into a shared drive "+
		"or an existing folder, and importing a form created by hand, need the drive scope", err, ScopeDrive)
}

// IsNotFound reports whether err is a 404 response from a Google API.
func IsNotFound(err error) bool {
	apiErr, ok := errors.AsType[*gapi.Error](err)
	return ok && apiErr.Code == http.StatusNotFound
}
