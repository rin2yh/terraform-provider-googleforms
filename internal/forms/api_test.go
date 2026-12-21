package forms

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-cmp/cmp"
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
func newTestClient(t *testing.T, status int, body string) (*Client, *[]recordedRequest) {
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

	c, err := NewClient(context.Background(),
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

	tests := []struct {
		name string
		call func(c *Client) error
		want recordedRequest
	}{
		{
			name: "create form with document title",
			call: func(c *Client) error {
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
			call: func(c *Client) error {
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
			call: func(c *Client) error { return c.SetPublishSettings(ctx, "f1", false, false) },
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
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, reqs := newTestClient(t, http.StatusOK, `{}`)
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
