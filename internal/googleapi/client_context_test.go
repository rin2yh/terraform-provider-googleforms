package googleapi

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
	"testing"

	"google.golang.org/api/option"
)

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
	b, err := json.Marshal(map[string]string{
		"type":           "service_account",
		"project_id":     "test-project",
		"private_key_id": "test-key-id",
		"private_key":    string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"client_email":   "sa@test-project.iam.gserviceaccount.com",
		"client_id":      "123",
		"token_uri":      tokenURL,
	})
	if err != nil {
		t.Fatalf("marshal credentials: %v", err)
	}
	return string(b)
}

// authorizedUserJSON returns user credentials (as made by gcloud auth
// application-default login) whose token endpoint is tokenURL.
func authorizedUserJSON(t *testing.T, tokenURL string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{
		"type":          "authorized_user",
		"client_id":     "test-client-id",
		"client_secret": "test-client-secret",
		"refresh_token": "test-refresh-token",
		"token_uri":     tokenURL,
	})
	if err != nil {
		t.Fatalf("marshal credentials: %v", err)
	}
	return string(b)
}

// Terraform cancels the ConfigureProvider context once that call returns, and
// the client is used afterwards. The client must still fetch tokens then.
func TestNewOutlivesCanceledContext(t *testing.T) {
	const token = "test-access-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			_, _ = io.WriteString(w, `{"access_token": "`+token+`", "token_type": "Bearer", "expires_in": 3600}`)
		case "/v1/forms/f1":
			if got := r.Header.Get("Authorization"); got != "Bearer "+token {
				t.Errorf("Authorization = %q, want the token from the token endpoint", got)
			}
			_, _ = io.WriteString(w, `{"formId": "f1"}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	saKey := serviceAccountJSON(t, srv.URL+"/token")

	tests := []struct {
		name string
		cfg  Config
	}{
		{name: "authorized user", cfg: Config{Credentials: authorizedUserJSON(t, srv.URL+"/token")}},
		{name: "service account key", cfg: Config{Credentials: saKey}},
		{name: "domain-wide delegation", cfg: Config{Credentials: saKey, ImpersonateUser: "user@example.com"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			c, err := newFromConfig(ctx, tt.cfg, option.WithEndpoint(srv.URL+"/"))
			if err != nil {
				t.Fatalf("newFromConfig() error = %v", err)
			}
			cancel()

			if _, err := c.GetForm(context.Background(), "f1"); err != nil {
				t.Fatalf("GetForm() after the build context was canceled: error = %v", err)
			}
		})
	}
}
