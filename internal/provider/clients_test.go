package provider

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"google.golang.org/api/option"

	"github.com/rin2yh/terraform-provider-googleforms/internal/auth"
)

const testAccessToken = "test-access-token"

// fakeGoogle is a fake token endpoint and Forms/Drive API. It records the
// X-Goog-User-Project header of each API call.
type fakeGoogle struct {
	srv                    *httptest.Server
	formsQuota, driveQuota []string
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	t.Helper()
	g := &fakeGoogle{}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/token" {
			_, _ = io.WriteString(w, `{"access_token": "`+testAccessToken+`", "token_type": "Bearer", "expires_in": 3600}`)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testAccessToken {
			t.Errorf("Authorization = %q, want the token from the token endpoint", got)
		}
		quota := r.Header.Get("X-Goog-User-Project")
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1/forms/"):
			g.formsQuota = append(g.formsQuota, quota)
			_, _ = io.WriteString(w, `{"formId": "f1"}`)
		case strings.HasPrefix(r.URL.Path, "/files/"):
			g.driveQuota = append(g.driveQuota, quota)
			_, _ = io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGoogle) tokenURL() string { return g.srv.URL + "/token" }

func (g *fakeGoogle) endpoint() option.ClientOption { return option.WithEndpoint(g.srv.URL + "/") }

// serviceAccountJSON returns a service account key whose token endpoint is
// tokenURL. The private key is generated for the test.
func serviceAccountJSON(t *testing.T, tokenURL string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	return marshalJSON(t, map[string]string{
		"type":           "service_account",
		"project_id":     "test-project",
		"private_key_id": "test-key-id",
		"private_key":    string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"client_email":   "sa@test-project.iam.gserviceaccount.com",
		"client_id":      "123",
		"token_uri":      tokenURL,
	})
}

// authorizedUserJSON returns user credentials (as made by gcloud auth
// application-default login) whose token endpoint is tokenURL. An empty
// quotaProject leaves quota_project_id out.
func authorizedUserJSON(t *testing.T, tokenURL, quotaProject string) string {
	t.Helper()
	m := map[string]string{
		"type":          "authorized_user",
		"client_id":     "test-client-id",
		"client_secret": "test-client-secret",
		"refresh_token": "test-refresh-token",
		"token_uri":     tokenURL,
	}
	if quotaProject != "" {
		m["quota_project_id"] = quotaProject
	}
	return marshalJSON(t, m)
}

func marshalJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal credentials: %v", err)
	}
	return string(b)
}

// Terraform cancels the ConfigureProvider context once that call returns, and
// the clients are used afterwards. They must still fetch tokens then.
func TestClientsOutliveCanceledContext(t *testing.T) {
	g := newFakeGoogle(t)
	saKey := serviceAccountJSON(t, g.tokenURL())

	tests := []struct {
		name string
		cfg  auth.Config
	}{
		{name: "authorized user", cfg: auth.Config{Credentials: authorizedUserJSON(t, g.tokenURL(), "")}},
		{name: "service account key", cfg: auth.Config{Credentials: saKey}},
		{name: "domain-wide delegation", cfg: auth.Config{Credentials: saKey, ImpersonateUser: "user@example.com"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			c, err := newClientsWithOptions(ctx, tt.cfg, g.endpoint())
			if err != nil {
				t.Fatalf("newClientsWithOptions() error = %v", err)
			}
			cancel()

			if _, err := c.forms.GetForm(context.Background(), "f1"); err != nil {
				t.Errorf("GetForm() after the build context was canceled: error = %v", err)
			}
			if _, err := c.drive.GetFileLocation(context.Background(), "f1"); err != nil {
				t.Errorf("GetFileLocation() after the build context was canceled: error = %v", err)
			}
		})
	}
}

func TestClientsSendQuotaProject(t *testing.T) {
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
			t.Setenv("GOOGLE_CLOUD_QUOTA_PROJECT", tt.env)
			g := newFakeGoogle(t)
			cfg := auth.Config{Credentials: authorizedUserJSON(t, g.tokenURL(), tt.quotaProject)}
			c, err := newClientsWithOptions(context.Background(), cfg, g.endpoint())
			if err != nil {
				t.Fatalf("newClientsWithOptions() error = %v", err)
			}
			if _, err := c.forms.GetForm(context.Background(), "f1"); err != nil {
				t.Fatalf("GetForm() error = %v", err)
			}
			if _, err := c.drive.GetFileLocation(context.Background(), "f1"); err != nil {
				t.Fatalf("GetFileLocation() error = %v", err)
			}

			want := []string{tt.want}
			if diff := cmp.Diff(want, g.formsQuota); diff != "" {
				t.Errorf("forms X-Goog-User-Project mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(want, g.driveQuota); diff != "" {
				t.Errorf("drive X-Goog-User-Project mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
