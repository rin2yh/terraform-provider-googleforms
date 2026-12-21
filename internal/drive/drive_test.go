package drive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	gapi "google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/rin2yh/terraform-provider-googleforms/internal/auth"
)

// recordedRequest is what the fake server saw for one call.
type recordedRequest struct {
	Method string
	Path   string
	Query  map[string]string
	Body   map[string]any
}

// newTestClient starts a fake API server that answers every call with status
// and body, and returns a client pointed at it together with the requests it
// received.
func newTestClient(t *testing.T, scopes []string, status int, body string) (*Client, *[]recordedRequest) {
	t.Helper()
	var reqs []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := recordedRequest{Method: r.Method, Path: r.URL.Path, Query: map[string]string{}}
		for k := range r.URL.Query() {
			if k == "alt" || k == "prettyPrint" {
				continue
			}
			rec.Query[k] = r.URL.Query().Get(k)
		}
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		if len(b) > 0 {
			if err := json.Unmarshal(b, &rec.Body); err != nil {
				t.Errorf("unmarshal body %q: %v", b, err)
			}
		}
		reqs = append(reqs, rec)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)

	c, err := NewClient(context.Background(), scopes,
		option.WithEndpoint(srv.URL+"/"),
		option.WithHTTPClient(srv.Client()),
	)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	return c, &reqs
}

func TestClientRequests(t *testing.T) {
	ctx := context.Background()
	allDrives := map[string]string{"supportsAllDrives": "true"}

	tests := []struct {
		name string
		call func(c *Client) error
		want recordedRequest
	}{
		{
			name: "trash file",
			call: func(c *Client) error { return c.TrashFile(ctx, "f1") },
			want: recordedRequest{
				Method: http.MethodPatch, Path: "/files/f1", Query: allDrives,
				Body: map[string]any{"trashed": true},
			},
		},
		{
			name: "get file location",
			call: func(c *Client) error {
				_, err := c.GetFileLocation(ctx, "f1")
				return err
			},
			want: recordedRequest{
				Method: http.MethodGet, Path: "/files/f1",
				Query: map[string]string{"supportsAllDrives": "true", "fields": "parents,driveId,trashed"},
			},
		},
		{
			name: "move file",
			call: func(c *Client) error { return c.MoveFile(ctx, "f1", "from", "to") },
			want: recordedRequest{
				Method: http.MethodPatch, Path: "/files/f1",
				Query: map[string]string{"supportsAllDrives": "true", "addParents": "to", "removeParents": "from"},
				Body:  map[string]any{},
			},
		},
		{
			name: "rename file",
			call: func(c *Client) error { return c.RenameFile(ctx, "f1", "New name") },
			want: recordedRequest{
				Method: http.MethodPatch, Path: "/files/f1",
				Query: map[string]string{"supportsAllDrives": "true", "fields": "id"},
				Body:  map[string]any{"name": "New name"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, reqs := newTestClient(t, auth.DefaultScopes, http.StatusOK, `{}`)
			if err := tt.call(c); err != nil {
				t.Fatalf("call error = %v", err)
			}
			if len(*reqs) != 1 {
				t.Fatalf("got %d requests, want 1", len(*reqs))
			}
			if diff := cmp.Diff(tt.want, (*reqs)[0]); diff != "" {
				t.Errorf("request mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// isStatus reports whether err wraps a Google API error with the status code.
func isStatus(err error, code int) bool {
	apiErr, ok := errors.AsType[*gapi.Error](err)
	return ok && apiErr.Code == code
}

func TestGetFileLocation(t *testing.T) {
	c, _ := newTestClient(t, auth.DefaultScopes, http.StatusOK,
		`{"parents": ["p1", "p2"], "driveId": "d1", "trashed": true}`)
	got, err := c.GetFileLocation(context.Background(), "f1")
	if err != nil {
		t.Fatalf("GetFileLocation() error = %v", err)
	}
	want := FileLocation{ParentID: "p1", DriveID: "d1", Trashed: true}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("GetFileLocation() mismatch (-want +got):\n%s", diff)
	}
}

func TestDriveCallsHintMissingDriveScope(t *testing.T) {
	ctx := context.Background()
	notFound := `{"error": {"code": 404, "message": "File not found"}}`

	c, _ := newTestClient(t, auth.DefaultScopes, http.StatusNotFound, notFound)
	err := c.MoveFile(ctx, "f1", "from", "to")
	if err == nil || !strings.Contains(err.Error(), auth.ScopeDrive+`"`) {
		t.Errorf("MoveFile() error = %v, want a hint about %s", err, auth.ScopeDrive)
	}
	if !isStatus(err, http.StatusNotFound) {
		t.Errorf("error %v does not wrap a 404 API error", err)
	}

	c, _ = newTestClient(t, []string{auth.ScopeFormsBody, auth.ScopeDrive}, http.StatusNotFound, notFound)
	err = c.MoveFile(ctx, "f1", "from", "to")
	if err == nil || strings.Contains(err.Error(), "provider's scopes") {
		t.Errorf("MoveFile() error = %v, want no hint when the drive scope is used", err)
	}
}

func TestRenameFileHintsMissingDriveScope(t *testing.T) {
	ctx := context.Background()
	forbidden := `{"error": {"code": 403, "message": "Insufficient permissions"}}`

	c, _ := newTestClient(t, auth.DefaultScopes, http.StatusForbidden, forbidden)
	err := c.RenameFile(ctx, "f1", "New name")
	if err == nil || !strings.Contains(err.Error(), auth.ScopeDrive+`"`) {
		t.Errorf("RenameFile() error = %v, want a hint about %s", err, auth.ScopeDrive)
	}

	c, _ = newTestClient(t, []string{auth.ScopeFormsBody, auth.ScopeDrive}, http.StatusForbidden, forbidden)
	err = c.RenameFile(ctx, "f1", "New name")
	if err == nil || strings.Contains(err.Error(), "provider's scopes") {
		t.Errorf("RenameFile() error = %v, want no hint when the drive scope is used", err)
	}
}

func TestWrapDriveError(t *testing.T) {
	forbidden := &gapi.Error{Code: http.StatusForbidden, Message: "forbidden"}
	notFound := &gapi.Error{Code: http.StatusNotFound, Message: "not found"}
	serverErr := &gapi.Error{Code: http.StatusInternalServerError, Message: "boom"}
	plain := errors.New("plain")

	tests := []struct {
		name     string
		err      error
		scopes   []string
		wantHint bool
	}{
		{name: "nil", err: nil, scopes: auth.DefaultScopes},
		{name: "403 without drive scope", err: forbidden, scopes: auth.DefaultScopes, wantHint: true},
		{name: "404 without drive scope", err: notFound, scopes: auth.DefaultScopes, wantHint: true},
		{name: "wrapped 404 without drive scope", err: fmt.Errorf("ctx: %w", notFound), scopes: auth.DefaultScopes, wantHint: true},
		{name: "403 with drive scope", err: forbidden, scopes: []string{auth.ScopeFormsBody, auth.ScopeDrive}},
		{name: "404 with drive scope", err: notFound, scopes: []string{auth.ScopeDrive}},
		{name: "500 without drive scope", err: serverErr, scopes: auth.DefaultScopes},
		{name: "non API error", err: plain, scopes: auth.DefaultScopes},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := wrapDriveError(tt.err, tt.scopes)
			if tt.err == nil {
				if got != nil {
					t.Fatalf("wrapDriveError(nil) = %v, want nil", got)
				}
				return
			}
			if !errors.Is(got, tt.err) {
				t.Errorf("wrapped error %v does not wrap %v", got, tt.err)
			}
			hasHint := got != tt.err
			if hasHint != tt.wantHint {
				t.Errorf("hint added = %v, want %v (error: %v)", hasHint, tt.wantHint, got)
			}
			if tt.wantHint {
				for _, want := range []string{auth.ScopeDrive + `"`, "drive.file", "import", "folder created by hand", "shared drives"} {
					if !strings.Contains(got.Error(), want) {
						t.Errorf("hint %q does not mention %q", got.Error(), want)
					}
				}
			}
		})
	}

	if !isStatus(wrapDriveError(notFound, auth.DefaultScopes), http.StatusNotFound) {
		t.Error("a wrapped 404 no longer exposes its status through errors.As")
	}
}
