// Package drive wraps the Google Drive file operations the provider needs:
// the location of a file, moving, renaming and trashing it. Every call
// supports shared drives.
package drive

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	drivev3 "google.golang.org/api/drive/v3"
	gapi "google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/rin2yh/terraform-provider-googleforms/internal/auth"
)

// FileLocation は Drive 上の置き場所。
type FileLocation struct {
	ParentID string // parents[0]
	DriveID  string // 共有ドライブ ID。My Drive なら ""
	Trashed  bool
}

// API is the set of Drive operations the provider needs.
type API interface {
	GetFileLocation(ctx context.Context, fileID string) (FileLocation, error)
	MoveFile(ctx context.Context, fileID, fromParentID, toParentID string) error
	RenameFile(ctx context.Context, fileID, name string) error
	TrashFile(ctx context.Context, fileID string) error
}

// Client calls the Drive API.
type Client struct {
	svc *drivev3.Service
	// scopes are the OAuth scopes of the credentials, used to explain 403 and
	// 404 errors.
	scopes []string
}

var _ API = (*Client)(nil)

// NewClient builds a Client. scopes are the OAuth scopes the credentials in
// opts request.
func NewClient(ctx context.Context, scopes []string, opts ...option.ClientOption) (*Client, error) {
	svc, err := drivev3.NewService(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("create drive service: %w", err)
	}
	return &Client{svc: svc, scopes: slices.Clone(scopes)}, nil
}

// GetFileLocation returns where the file is.
func (c *Client) GetFileLocation(ctx context.Context, fileID string) (FileLocation, error) {
	f, err := c.svc.Files.Get(fileID).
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

// MoveFile moves the file from one parent folder to another.
func (c *Client) MoveFile(ctx context.Context, fileID, fromParentID, toParentID string) error {
	_, err := c.svc.Files.Update(fileID, &drivev3.File{}).
		AddParents(toParentID).
		RemoveParents(fromParentID).
		SupportsAllDrives(true).
		Context(ctx).
		Do()
	return wrapDriveError(err, c.scopes)
}

// RenameFile changes the file name.
func (c *Client) RenameFile(ctx context.Context, fileID, name string) error {
	_, err := c.svc.Files.Update(fileID, &drivev3.File{Name: name}).
		SupportsAllDrives(true).
		Fields("id").
		Context(ctx).
		Do()
	return wrapDriveError(err, c.scopes)
}

// TrashFile moves the file to the trash.
func (c *Client) TrashFile(ctx context.Context, fileID string) error {
	_, err := c.svc.Files.Update(fileID, &drivev3.File{Trashed: true}).
		SupportsAllDrives(true).
		Context(ctx).
		Do()
	return wrapDriveError(err, c.scopes)
}

// wrapDriveError adds a hint to a Drive 403 or 404 error when the client
// lacks the full drive scope, since drive.file cannot see files the provider
// did not create. The original error stays reachable through errors.As.
func wrapDriveError(err error, scopes []string) error {
	if err == nil || slices.Contains(scopes, auth.ScopeDrive) {
		return err
	}
	apiErr, ok := errors.AsType[*gapi.Error](err)
	if !ok || (apiErr.Code != http.StatusForbidden && apiErr.Code != http.StatusNotFound) {
		return err
	}
	return fmt.Errorf("%w; add %q to the provider's scopes: the default drive.file scope reaches only "+
		"files the provider created, so importing an existing form, placing a form in a folder created by hand, "+
		"and shared drives need the drive scope", err, auth.ScopeDrive)
}
