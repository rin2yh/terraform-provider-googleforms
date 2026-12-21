package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"golang.org/x/oauth2"
)

const (
	testClientID     = "client-123.apps.googleusercontent.com"
	testClientSecret = "secret-xyz"
	testCode         = "auth-code-456"
	testRefresh      = "refresh-789"
)

func TestParseClientSecret(t *testing.T) {
	tests := []struct {
		name    string
		data    string
		want    clientSecret
		wantErr string
	}{
		{
			name: "desktop app",
			data: `{"installed":{"client_id":"id","client_secret":"s","auth_uri":"https://a/auth","token_uri":"https://a/token","redirect_uris":["http://localhost"]}}`,
			want: clientSecret{ClientID: "id", ClientSecret: "s", AuthURI: "https://a/auth", TokenURI: "https://a/token"},
		},
		{
			name: "default endpoints",
			data: `{"installed":{"client_id":"id","client_secret":"s"}}`,
			want: clientSecret{ClientID: "id", ClientSecret: "s", AuthURI: "https://accounts.google.com/o/oauth2/auth", TokenURI: "https://oauth2.googleapis.com/token"},
		},
		{name: "web client", data: `{"web":{"client_id":"id","client_secret":"s"}}`, wantErr: "デスクトップ アプリ"},
		{name: "no installed", data: `{"type":"authorized_user"}`, wantErr: `"installed"`},
		{name: "no secret", data: `{"installed":{"client_id":"id"}}`, wantErr: "client_secret"},
		{name: "not json", data: `secret-xyz`, wantErr: "解釈できません"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseClientSecret([]byte(tt.data))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}
				if strings.Contains(err.Error(), "secret-xyz") {
					t.Errorf("error leaks the input: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if d := cmp.Diff(tt.want, got); d != "" {
				t.Errorf("(-want +got):\n%s", d)
			}
		})
	}
}

func TestMergeScopes(t *testing.T) {
	tests := []struct {
		extra string
		want  []string
	}{
		{"", []string{defaultScope}},
		{"https://www.googleapis.com/auth/drive", []string{defaultScope, "https://www.googleapis.com/auth/drive"}},
		{" a , ,b,a," + defaultScope, []string{defaultScope, "a", "b"}},
	}
	for _, tt := range tests {
		if d := cmp.Diff(tt.want, mergeScopes(tt.extra)); d != "" {
			t.Errorf("mergeScopes(%q) (-want +got):\n%s", tt.extra, d)
		}
	}
}

func TestCallbackHandler(t *testing.T) {
	tests := []struct {
		name       string
		query      string
		wantStatus int
		wantCode   string
		wantErr    string // empty with wantCode empty means no result
	}{
		{"success", "state=s1&code=c1", http.StatusOK, "c1", ""},
		{"wrong state", "state=bad&code=c1", http.StatusBadRequest, "", ""},
		{"missing state", "code=c1", http.StatusBadRequest, "", ""},
		{"denied", "state=s1&error=access_denied", http.StatusBadRequest, "", "access_denied"},
		{"no code", "state=s1", http.StatusBadRequest, "", "認可コード"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results := make(chan callbackResult, 1)
			rec := httptest.NewRecorder()
			callbackHandler("s1", results).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?"+tt.query, nil))
			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			select {
			case res := <-results:
				if res.code != tt.wantCode {
					t.Errorf("code = %q, want %q", res.code, tt.wantCode)
				}
				if tt.wantErr == "" && res.err != nil || tt.wantErr != "" && (res.err == nil || !strings.Contains(res.err.Error(), tt.wantErr)) {
					t.Errorf("err = %v, want %q", res.err, tt.wantErr)
				}
			default:
				if tt.wantCode != "" || tt.wantErr != "" {
					t.Error("no result delivered")
				}
			}
		})
	}
}

func TestCallbackHandlerOtherPath(t *testing.T) {
	results := make(chan callbackResult, 1)
	rec := httptest.NewRecorder()
	callbackHandler("s1", results).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/favicon.ico", nil))
	if rec.Code != http.StatusNotFound || len(results) != 0 {
		t.Errorf("status = %d, results = %d; want 404 and none", rec.Code, len(results))
	}
}

// fakeGoogle is a token endpoint and a browser. The browser checks the
// authorization URL and follows the redirect; the token endpoint checks the
// PKCE verifier against the challenge the browser saw.
type fakeGoogle struct {
	t         *testing.T
	token     *httptest.Server
	challenge string
	authQuery url.Values
	// tokenResponse is the token endpoint's reply; status defaults to 200.
	tokenStatus   int
	tokenResponse string
	// beforeRedirect, if set, runs in the browser before the real redirect.
	beforeRedirect func(redirect string)
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	g := &fakeGoogle{t: t, tokenResponse: `{"access_token":"at","token_type":"Bearer","expires_in":3600,"refresh_token":"` + testRefresh + `"}`}
	g.token = httptest.NewServer(http.HandlerFunc(g.serveToken))
	t.Cleanup(g.token.Close)
	return g
}

func (g *fakeGoogle) client() clientSecret {
	return clientSecret{ClientID: testClientID, ClientSecret: testClientSecret, AuthURI: "https://accounts.example/auth", TokenURI: g.token.URL}
}

func (g *fakeGoogle) serveToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	want := map[string]string{
		"grant_type":    "authorization_code",
		"code":          testCode,
		"client_id":     testClientID,
		"client_secret": testClientSecret,
		"redirect_uri":  g.authQuery.Get("redirect_uri"),
	}
	for k, v := range want {
		if got := r.PostForm.Get(k); got != v {
			g.t.Errorf("token request %s = %q, want %q", k, got, v)
		}
	}
	if got := oauth2.S256ChallengeFromVerifier(r.PostForm.Get("code_verifier")); got != g.challenge {
		g.t.Errorf("code_verifier does not match the S256 challenge")
	}
	w.Header().Set("Content-Type", "application/json")
	if g.tokenStatus != 0 {
		w.WriteHeader(g.tokenStatus)
	}
	_, _ = io.WriteString(w, g.tokenResponse)
}

func (g *fakeGoogle) open(authURL string) error {
	u, err := url.Parse(authURL)
	if err != nil {
		return err
	}
	g.authQuery = u.Query()
	g.challenge = g.authQuery.Get("code_challenge")
	redirect := g.authQuery.Get("redirect_uri")
	if g.beforeRedirect != nil {
		g.beforeRedirect(redirect)
	}
	resp, err := http.Get(redirect + "?" + url.Values{"code": {testCode}, "state": {g.authQuery.Get("state")}}.Encode())
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

func runAuthorize(t *testing.T, g *fakeGoogle, scopes []string) (*oauth2.Token, string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	tok, err := authorize(ctx, g.client(), scopes, listen(t), g.open, &stderr)
	return tok, stderr.String(), err
}

func TestAuthorize(t *testing.T) {
	g := newFakeGoogle(t)
	scopes := mergeScopes("https://www.googleapis.com/auth/drive")
	tok, stderr, err := runAuthorize(t, g, scopes)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if tok.RefreshToken != testRefresh {
		t.Errorf("refresh token = %q, want %q", tok.RefreshToken, testRefresh)
	}

	q := g.authQuery
	wantQuery := map[string]string{
		"client_id":             testClientID,
		"response_type":         "code",
		"access_type":           "offline",
		"prompt":                "consent",
		"code_challenge_method": "S256",
		"scope":                 strings.Join(scopes, " "),
	}
	for k, v := range wantQuery {
		if got := q.Get(k); got != v {
			t.Errorf("auth URL %s = %q, want %q", k, got, v)
		}
	}
	if q.Get("client_secret") != "" {
		t.Error("auth URL carries the client secret")
	}
	if len(q.Get("state")) < 32 || g.challenge == "" {
		t.Errorf("state = %q, code_challenge = %q; want both set", q.Get("state"), g.challenge)
	}
	redirect, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || redirect.Scheme != "http" || redirect.Hostname() != "127.0.0.1" || redirect.Port() == "0" {
		t.Errorf("redirect_uri = %q, want http://127.0.0.1:<port>/", q.Get("redirect_uri"))
	}
	if !strings.Contains(stderr, "https://accounts.example/auth?") {
		t.Errorf("stderr does not show the authorization URL:\n%s", stderr)
	}
}

func TestAuthorizeIgnoresWrongState(t *testing.T) {
	g := newFakeGoogle(t)
	g.beforeRedirect = func(redirect string) {
		resp, err := http.Get(redirect + "?code=evil&state=forged")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("forged redirect status = %d, want 400", resp.StatusCode)
		}
	}
	tok, _, err := runAuthorize(t, g, []string{defaultScope})
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if tok.RefreshToken != testRefresh {
		t.Errorf("refresh token = %q", tok.RefreshToken)
	}
}

func TestAuthorizeFailures(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		response string
		wantErr  string
	}{
		{"no refresh token", 0, `{"access_token":"at","token_type":"Bearer","expires_in":3600}`, "refresh token が返りませんでした"},
		{"token error", http.StatusBadRequest, `{"error":"invalid_grant","error_description":"Bad Request","debug":"` + testClientSecret + `"}`, "invalid_grant: Bad Request"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newFakeGoogle(t)
			g.tokenStatus, g.tokenResponse = tt.status, tt.response
			_, stderr, err := runAuthorize(t, g, []string{defaultScope})
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
			}
			for _, secret := range []string{testClientSecret, testCode, testRefresh, "at"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error leaks %q: %v", secret, err)
				}
			}
			if strings.Contains(stderr, testClientSecret) {
				t.Errorf("stderr leaks the client secret:\n%s", stderr)
			}
		})
	}
}

func TestAuthorizeTimeout(t *testing.T) {
	g := newFakeGoogle(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := authorize(ctx, g.client(), []string{defaultScope}, listen(t), nil, io.Discard)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
}

func TestWriteCredentials(t *testing.T) {
	var buf bytes.Buffer
	c := clientSecret{ClientID: testClientID, ClientSecret: testClientSecret}
	if err := writeCredentials(&buf, c, &oauth2.Token{AccessToken: "at", RefreshToken: testRefresh}); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(buf.String(), "\n"); n != 1 || !strings.HasSuffix(buf.String(), "\n") {
		t.Errorf("output is not one line: %q", buf.String())
	}
	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"type":          "authorized_user",
		"client_id":     testClientID,
		"client_secret": testClientSecret,
		"refresh_token": testRefresh,
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("(-want +got):\n%s", d)
	}
}

func TestRunErrors(t *testing.T) {
	dir := t.TempDir()
	web := filepath.Join(dir, "web.json")
	if err := os.WriteFile(web, []byte(`{"web":{"client_id":"id","client_secret":"s"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"no client file", nil, "--client-secret-file"},
		{"missing file", []string{"--client-secret-file", filepath.Join(dir, "none.json")}, "読めません"},
		{"web client", []string{"--client-secret-file", web}, "デスクトップ アプリ"},
		{"extra args", []string{"--client-secret-file", web, "x"}, "余分な引数"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := run(context.Background(), tt.args, &stdout, &stderr)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want empty", stdout.String())
			}
		})
	}
}

func TestRunHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := run(context.Background(), []string{"--help"}, &stdout, &stderr)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("err = %v, want flag.ErrHelp", err)
	}
	for _, s := range []string{"--client-secret-file", "GOOGLEFORMS_CREDENTIALS", "gh secret set", "drive.file"} {
		if !strings.Contains(stderr.String(), s) {
			t.Errorf("help lacks %q", s)
		}
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want empty", stdout.String())
	}
}
