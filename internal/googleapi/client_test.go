package googleapi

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
	"golang.org/x/oauth2"
	gapi "google.golang.org/api/googleapi"
	"google.golang.org/api/option"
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
func newTestClient(t *testing.T, scopes []string, status int, body string) (*client, *[]recordedRequest) {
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

	c, err := newClient(context.Background(), scopes,
		option.WithEndpoint(srv.URL+"/"),
		option.WithHTTPClient(srv.Client()),
	)
	if err != nil {
		t.Fatalf("newClient() error = %v", err)
	}
	return c, &reqs
}

func TestClientRequests(t *testing.T) {
	ctx := context.Background()
	allDrives := map[string]string{"supportsAllDrives": "true"}

	tests := []struct {
		name string
		call func(c *client) error
		want recordedRequest
	}{
		{
			name: "create form with document title",
			call: func(c *client) error {
				_, err := c.CreateForm(ctx, "Title", "Doc title")
				return err
			},
			want: recordedRequest{
				Method: http.MethodPost, Path: "/v1/forms", Query: map[string]string{},
				Body: map[string]any{"info": map[string]any{"title": "Title", "documentTitle": "Doc title"}},
			},
		},
		{
			name: "create form without document title",
			call: func(c *client) error {
				_, err := c.CreateForm(ctx, "Title", "")
				return err
			},
			want: recordedRequest{
				Method: http.MethodPost, Path: "/v1/forms", Query: map[string]string{},
				Body: map[string]any{"info": map[string]any{"title": "Title"}},
			},
		},
		{
			name: "set publish settings sends false values",
			call: func(c *client) error { return c.SetPublishSettings(ctx, "f1", false, false) },
			want: recordedRequest{
				Method: http.MethodPost, Path: "/v1/forms/f1:setPublishSettings", Query: map[string]string{},
				Body: map[string]any{
					"publishSettings": map[string]any{
						"publishState": map[string]any{"isPublished": false, "isAcceptingResponses": false},
					},
					"updateMask": "publishState",
				},
			},
		},
		{
			name: "trash form",
			call: func(c *client) error { return c.TrashForm(ctx, "f1") },
			want: recordedRequest{
				Method: http.MethodPatch, Path: "/files/f1", Query: allDrives,
				Body: map[string]any{"trashed": true},
			},
		},
		{
			name: "get file location",
			call: func(c *client) error {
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
			call: func(c *client) error { return c.MoveFile(ctx, "f1", "from", "to") },
			want: recordedRequest{
				Method: http.MethodPatch, Path: "/files/f1",
				Query: map[string]string{"supportsAllDrives": "true", "addParents": "to", "removeParents": "from"},
				Body:  map[string]any{},
			},
		},
		{
			name: "rename file",
			call: func(c *client) error { return c.RenameFile(ctx, "f1", "New name") },
			want: recordedRequest{
				Method: http.MethodPatch, Path: "/files/f1",
				Query: map[string]string{"supportsAllDrives": "true", "fields": "id"},
				Body:  map[string]any{"name": "New name"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, reqs := newTestClient(t, DefaultScopes, http.StatusOK, `{}`)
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

func TestGetFileLocation(t *testing.T) {
	c, _ := newTestClient(t, DefaultScopes, http.StatusOK,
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

	c, _ := newTestClient(t, DefaultScopes, http.StatusNotFound, notFound)
	err := c.MoveFile(ctx, "f1", "from", "to")
	if err == nil || !strings.Contains(err.Error(), ScopeDrive+`"`) {
		t.Errorf("MoveFile() error = %v, want a hint about %s", err, ScopeDrive)
	}
	if !IsNotFound(err) {
		t.Errorf("IsNotFound(%v) = false, want true", err)
	}

	c, _ = newTestClient(t, []string{ScopeFormsBody, ScopeDrive}, http.StatusNotFound, notFound)
	err = c.MoveFile(ctx, "f1", "from", "to")
	if err == nil || strings.Contains(err.Error(), "provider's scopes") {
		t.Errorf("MoveFile() error = %v, want no hint when the drive scope is used", err)
	}
}

func TestRenameFileHintsMissingDriveScope(t *testing.T) {
	ctx := context.Background()
	forbidden := `{"error": {"code": 403, "message": "Insufficient permissions"}}`

	c, _ := newTestClient(t, DefaultScopes, http.StatusForbidden, forbidden)
	err := c.RenameFile(ctx, "f1", "New name")
	if err == nil || !strings.Contains(err.Error(), ScopeDrive+`"`) {
		t.Errorf("RenameFile() error = %v, want a hint about %s", err, ScopeDrive)
	}

	c, _ = newTestClient(t, []string{ScopeFormsBody, ScopeDrive}, http.StatusForbidden, forbidden)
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
		{name: "nil", err: nil, scopes: DefaultScopes},
		{name: "403 without drive scope", err: forbidden, scopes: DefaultScopes, wantHint: true},
		{name: "404 without drive scope", err: notFound, scopes: DefaultScopes, wantHint: true},
		{name: "wrapped 404 without drive scope", err: fmt.Errorf("ctx: %w", notFound), scopes: DefaultScopes, wantHint: true},
		{name: "403 with drive scope", err: forbidden, scopes: []string{ScopeFormsBody, ScopeDrive}},
		{name: "404 with drive scope", err: notFound, scopes: []string{ScopeDrive}},
		{name: "500 without drive scope", err: serverErr, scopes: DefaultScopes},
		{name: "non API error", err: plain, scopes: DefaultScopes},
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
			if tt.wantHint && !strings.Contains(got.Error(), ScopeDrive+`"`) {
				t.Errorf("hint %q does not name %s", got.Error(), ScopeDrive)
			}
		})
	}

	if !IsNotFound(wrapDriveError(notFound, DefaultScopes)) {
		t.Error("IsNotFound() = false for a wrapped 404")
	}
	if IsNotFound(wrapDriveError(forbidden, DefaultScopes)) {
		t.Error("IsNotFound() = true for a wrapped 403")
	}
}

func TestClientSendsQuotaProject(t *testing.T) {
	tests := []struct {
		name         string
		quotaProject string // from the credential file
		env          string // GOOGLE_CLOUD_QUOTA_PROJECT
		want         string
	}{
		{name: "with quota project", quotaProject: "quota-project", want: "quota-project"},
		{name: "without quota project", want: ""},
		{name: "env overrides credential file", quotaProject: "quota-project", env: "env-project", want: "env-project"},
		{name: "env only", env: "env-project", want: "env-project"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(quotaProjectEnv, tt.env)
			var forms, drive []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				h := r.Header.Get("X-Goog-User-Project")
				if strings.HasPrefix(r.URL.Path, "/v1/forms") {
					forms = append(forms, h)
				} else {
					drive = append(drive, h)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
					t.Errorf("Authorization = %q, want the static test token", got)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{}`)
			}))
			t.Cleanup(srv.Close)

			ts := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "test-token"})
			opts := append(authOptions(ts, tt.quotaProject), option.WithEndpoint(srv.URL+"/"))
			c, err := newClient(context.Background(), DefaultScopes, opts...)
			if err != nil {
				t.Fatalf("newClient() error = %v", err)
			}
			if _, err := c.GetForm(context.Background(), "f1"); err != nil {
				t.Fatalf("GetForm() error = %v", err)
			}
			if _, err := c.GetFileLocation(context.Background(), "f1"); err != nil {
				t.Fatalf("GetFileLocation() error = %v", err)
			}

			want := []string{tt.want}
			if diff := cmp.Diff(want, forms); diff != "" {
				t.Errorf("forms X-Goog-User-Project mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(want, drive); diff != "" {
				t.Errorf("drive X-Goog-User-Project mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
