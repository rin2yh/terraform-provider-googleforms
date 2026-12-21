package googleapi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// fakeServiceAccountKey is a service account key JSON that parses but cannot
// sign tokens. The tests never request a token, so they stay offline.
const fakeServiceAccountKey = `{
  "type": "service_account",
  "project_id": "test-project",
  "private_key_id": "test-key-id",
  "private_key": "not-a-real-key",
  "client_email": "sa@test-project.iam.gserviceaccount.com",
  "client_id": "1234567890",
  "token_uri": "https://oauth2.googleapis.com/token"
}`

const fakeAuthorizedUser = `{
  "type": "authorized_user",
  "client_id": "client-id",
  "client_secret": "client-secret",
  "refresh_token": "refresh-token"
}`

func TestResolveScopes(t *testing.T) {
	got := resolveScopes(nil)
	want := []string{ScopeFormsBody, ScopeDriveFile}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("resolveScopes(nil) mismatch (-want +got):\n%s", diff)
	}

	// The result must not share memory with DefaultScopes.
	got[0] = "changed"
	_ = append(got[:1], "appended")
	if diff := cmp.Diff(want, DefaultScopes); diff != "" {
		t.Errorf("DefaultScopes was modified (-want +got):\n%s", diff)
	}

	custom := []string{ScopeFormsBody, ScopeDrive}
	if diff := cmp.Diff(custom, resolveScopes(custom)); diff != "" {
		t.Errorf("resolveScopes(custom) mismatch (-want +got):\n%s", diff)
	}
}

func TestLoadCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key.json")
	if err := os.WriteFile(path, []byte(fakeServiceAccountKey), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "empty", in: "", want: ""},
		{name: "blank", in: "  \n", want: ""},
		{name: "json content", in: "\n" + fakeAuthorizedUser, want: fakeAuthorizedUser},
		{name: "file path", in: path, want: fakeServiceAccountKey},
		{name: "missing file", in: filepath.Join(t.TempDir(), "missing.json"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadCredentials(tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("loadCredentials() error = %v, wantErr %v", err, tt.wantErr)
			}
			if string(got) != tt.want {
				t.Errorf("loadCredentials() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestImpersonationConfig(t *testing.T) {
	scopes := []string{ScopeFormsBody, ScopeDrive}
	conf, err := impersonationConfig([]byte(fakeServiceAccountKey), "user@example.com", scopes)
	if err != nil {
		t.Fatalf("impersonationConfig() error = %v", err)
	}
	if conf.Subject != "user@example.com" {
		t.Errorf("Subject = %q, want %q", conf.Subject, "user@example.com")
	}
	if conf.Email != "sa@test-project.iam.gserviceaccount.com" {
		t.Errorf("Email = %q", conf.Email)
	}
	if diff := cmp.Diff(scopes, conf.Scopes); diff != "" {
		t.Errorf("Scopes mismatch (-want +got):\n%s", diff)
	}
}

func TestImpersonationConfigRejectsNonServiceAccount(t *testing.T) {
	_, err := impersonationConfig([]byte(fakeAuthorizedUser), "user@example.com", DefaultScopes)
	if !errors.Is(err, errImpersonateNeedsServiceAccount) {
		t.Errorf("error = %v, want %v", err, errImpersonateNeedsServiceAccount)
	}
}

func TestTokenSource(t *testing.T) {
	ctx := context.Background()
	scopes := resolveScopes(nil)

	tests := []struct {
		name        string
		credentials string
		impersonate string
		adcFile     string // GOOGLE_APPLICATION_CREDENTIALS content, used when credentials is empty
		wantErr     error  // matched with errors.Is when set
		wantAnyErr  bool
	}{
		{name: "service account", credentials: fakeServiceAccountKey},
		{name: "service account with impersonation", credentials: fakeServiceAccountKey, impersonate: "user@example.com"},
		{name: "authorized user", credentials: fakeAuthorizedUser},
		{
			name:        "authorized user with impersonation",
			credentials: fakeAuthorizedUser,
			impersonate: "user@example.com",
			wantErr:     errImpersonateNeedsServiceAccount,
		},
		{name: "unsupported type", credentials: `{"type": "gdch_service_account"}`, wantAnyErr: true},
		{name: "broken json", credentials: `{"type":`, wantAnyErr: true},
		{name: "adc service account with impersonation", adcFile: fakeServiceAccountKey, impersonate: "user@example.com"},
		{name: "adc authorized user", adcFile: fakeAuthorizedUser},
		{
			name:        "adc authorized user with impersonation",
			adcFile:     fakeAuthorizedUser,
			impersonate: "user@example.com",
			wantErr:     errImpersonateNeedsServiceAccount,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Keep ADC lookup on the test file and off the developer's real credentials.
			t.Setenv("HOME", t.TempDir())
			t.Setenv("CLOUDSDK_CONFIG", t.TempDir())
			adc := filepath.Join(t.TempDir(), "adc.json")
			if tt.adcFile != "" {
				if err := os.WriteFile(adc, []byte(tt.adcFile), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", adc)

			ts, _, err := tokenSource(ctx, tt.credentials, tt.impersonate, scopes)
			switch {
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("tokenSource() error = %v, want %v", err, tt.wantErr)
				}
			case tt.wantAnyErr:
				if err == nil {
					t.Fatal("tokenSource() error = nil, want an error")
				}
			default:
				if err != nil {
					t.Fatalf("tokenSource() error = %v", err)
				}
				if ts == nil {
					t.Fatal("tokenSource() returned a nil token source")
				}
			}
		})
	}
}

const fakeAuthorizedUserWithQuota = `{
  "type": "authorized_user",
  "client_id": "client-id",
  "client_secret": "client-secret",
  "refresh_token": "refresh-token",
  "quota_project_id": "quota-project"
}`

func TestTokenSourceQuotaProject(t *testing.T) {
	ctx := context.Background()
	scopes := resolveScopes(nil)

	tests := []struct {
		name        string
		credentials string
		adcFile     string
		want        string
	}{
		{name: "credentials with quota project", credentials: fakeAuthorizedUserWithQuota, want: "quota-project"},
		{name: "credentials without quota project", credentials: fakeAuthorizedUser, want: ""},
		{name: "adc with quota project", adcFile: fakeAuthorizedUserWithQuota, want: "quota-project"},
		{name: "adc without quota project", adcFile: fakeServiceAccountKey, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("CLOUDSDK_CONFIG", t.TempDir())
			adc := filepath.Join(t.TempDir(), "adc.json")
			if tt.adcFile != "" {
				if err := os.WriteFile(adc, []byte(tt.adcFile), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", adc)

			_, credJSON, err := tokenSource(ctx, tt.credentials, "", scopes)
			if err != nil {
				t.Fatalf("tokenSource() error = %v", err)
			}
			if got := quotaProjectID(credJSON); got != tt.want {
				t.Errorf("quotaProjectID() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestQuotaProjectID(t *testing.T) {
	tests := []struct {
		name string
		in   []byte
		want string
	}{
		{name: "nil", in: nil, want: ""},
		{name: "broken json", in: []byte(`{`), want: ""},
		{name: "missing", in: []byte(fakeAuthorizedUser), want: ""},
		{name: "present", in: []byte(fakeAuthorizedUserWithQuota), want: "quota-project"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := quotaProjectID(tt.in); got != tt.want {
				t.Errorf("quotaProjectID() = %q, want %q", got, tt.want)
			}
		})
	}
}
