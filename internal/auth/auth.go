// Package auth resolves the provider's credentials and OAuth scopes into the
// options that authenticate the Google API clients.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"golang.org/x/oauth2/jwt"
	"google.golang.org/api/option"
)

// Config holds the authentication settings of the provider.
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
// created, and the Forms API accepts it for the forms the provider manages.
// Do not modify it; callers that need to change the list must copy it first.
var DefaultScopes = []string{ScopeDriveFile}

// Credentials is the resolved authentication for the Google API clients.
type Credentials struct {
	// Scopes are the OAuth scopes the token source requests.
	Scopes      []string
	TokenSource oauth2.TokenSource
	// QuotaProject is the quota_project_id of the credential file, or "".
	QuotaProject string
}

// Resolve resolves cfg into Credentials. The token source outlives ctx: ctx
// is used only while resolving, and its cancellation does not reach later
// token requests. Terraform cancels the ConfigureProvider context as soon as
// that call returns, while the token source keeps the context it is built
// with for every later token request.
func Resolve(ctx context.Context, cfg Config) (*Credentials, error) {
	ctx = context.WithoutCancel(ctx)
	scopes := resolveScopes(cfg.Scopes)
	ts, credJSON, err := tokenSource(ctx, cfg.Credentials, cfg.ImpersonateUser, scopes)
	if err != nil {
		return nil, err
	}
	return &Credentials{Scopes: scopes, TokenSource: ts, QuotaProject: quotaProjectID(credJSON)}, nil
}

// ClientOptions returns the options that authenticate a Google API client
// with c.
func (c *Credentials) ClientOptions() []option.ClientOption {
	return authOptions(c.TokenSource, c.QuotaProject)
}

// allowedCredentialTypes are the credential JSON types accepted from the
// provider configuration. Other types are rejected before they reach the
// auth library.
var allowedCredentialTypes = []google.CredentialsType{
	google.ServiceAccount,
	google.AuthorizedUser,
	google.ImpersonatedServiceAccount,
	google.ExternalAccount,
}

// resolveScopes returns a copy of scopes, or a copy of DefaultScopes when none are set.
func resolveScopes(scopes []string) []string {
	if len(scopes) == 0 {
		return slices.Clone(DefaultScopes)
	}
	return slices.Clone(scopes)
}

// loadCredentials returns the credential JSON for the credentials setting,
// which is either the JSON content itself or a path to it. It returns nil when
// the setting is empty.
func loadCredentials(credentials string) ([]byte, error) {
	credentials = strings.TrimSpace(credentials)
	if credentials == "" {
		return nil, nil
	}
	if strings.HasPrefix(credentials, "{") {
		return []byte(credentials), nil
	}
	b, err := os.ReadFile(credentials)
	if err != nil {
		return nil, fmt.Errorf("read credentials file: %w", err)
	}
	return b, nil
}

// credentialType reads the "type" field of a credential JSON.
func credentialType(credJSON []byte) (google.CredentialsType, error) {
	var f struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(credJSON, &f); err != nil {
		return "", fmt.Errorf("parse credentials JSON: %w", err)
	}
	return google.CredentialsType(f.Type), nil
}

// errImpersonateNeedsServiceAccount is returned when impersonate_user is set
// but the credentials are not a service account key.
var errImpersonateNeedsServiceAccount = errors.New("impersonate_user requires a service account key (credentials of type \"service_account\")")

// impersonatedTokenSource returns a token source acting as user through
// domain-wide delegation with a service account key.
func impersonatedTokenSource(ctx context.Context, credJSON []byte, user string, scopes []string) (oauth2.TokenSource, error) {
	conf, err := impersonationConfig(credJSON, user, scopes)
	if err != nil {
		return nil, err
	}
	return conf.TokenSource(ctx), nil
}

// impersonationConfig builds the JWT config that acts as user with the
// service account key credJSON.
func impersonationConfig(credJSON []byte, user string, scopes []string) (*jwt.Config, error) {
	typ, err := credentialType(credJSON)
	if err != nil {
		return nil, err
	}
	if typ != google.ServiceAccount {
		return nil, errImpersonateNeedsServiceAccount
	}
	conf, err := google.JWTConfigFromJSON(credJSON, scopes...)
	if err != nil {
		return nil, fmt.Errorf("parse service account key: %w", err)
	}
	conf.Subject = user
	return conf, nil
}

// quotaProjectID reads the "quota_project_id" field of a credential JSON. It
// returns "" when credJSON is nil or has no such field.
func quotaProjectID(credJSON []byte) string {
	if credJSON == nil {
		return ""
	}
	var f struct {
		QuotaProjectID string `json:"quota_project_id"`
	}
	if err := json.Unmarshal(credJSON, &f); err != nil {
		return ""
	}
	return f.QuotaProjectID
}

// tokenSource resolves credentials into a token source for scopes. Credentials
// come from the credentials setting, or from Application Default Credentials
// when it is empty. impersonateUser, if set, is the user to act as through
// domain-wide delegation. It also returns the credential JSON the token
// source was built from, or nil when ADC came from the environment without a
// file (e.g. the GCE metadata server).
func tokenSource(ctx context.Context, credentials, impersonateUser string, scopes []string) (oauth2.TokenSource, []byte, error) {
	credJSON, err := loadCredentials(credentials)
	if err != nil {
		return nil, nil, err
	}

	if credJSON == nil {
		creds, err := google.FindDefaultCredentials(ctx, scopes...)
		if err != nil {
			return nil, nil, fmt.Errorf("find application default credentials: %w", err)
		}
		if impersonateUser == "" {
			return creds.TokenSource, creds.JSON, nil
		}
		if creds.JSON == nil {
			return nil, nil, errImpersonateNeedsServiceAccount
		}
		ts, err := impersonatedTokenSource(ctx, creds.JSON, impersonateUser, scopes)
		return ts, creds.JSON, err
	}

	if impersonateUser != "" {
		ts, err := impersonatedTokenSource(ctx, credJSON, impersonateUser, scopes)
		return ts, credJSON, err
	}

	typ, err := credentialType(credJSON)
	if err != nil {
		return nil, nil, err
	}
	if !slices.Contains(allowedCredentialTypes, typ) {
		return nil, nil, fmt.Errorf("unsupported credentials type %q", typ)
	}
	creds, err := google.CredentialsFromJSONWithType(ctx, credJSON, typ, scopes...)
	if err != nil {
		return nil, nil, fmt.Errorf("load credentials: %w", err)
	}
	return creds.TokenSource, credJSON, nil
}

// quotaProjectEnv names the environment variable that overrides the quota
// project. The API client library reads it itself when no quota project
// option is given.
const quotaProjectEnv = "GOOGLE_CLOUD_QUOTA_PROJECT"

// authOptions returns the client options that authenticate with ts. The quota
// project from the credential file, quotaProject, is sent through the
// x-goog-user-project header only when GOOGLE_CLOUD_QUOTA_PROJECT is empty, so
// that the environment variable keeps precedence.
func authOptions(ts oauth2.TokenSource, quotaProject string) []option.ClientOption {
	opts := []option.ClientOption{option.WithTokenSource(ts)}
	if quotaProject != "" && os.Getenv(quotaProjectEnv) == "" {
		opts = append(opts, option.WithQuotaProject(quotaProject))
	}
	return opts
}
