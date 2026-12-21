package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

const defaultScope = "https://www.googleapis.com/auth/drive.file"

// clientSecret is the "installed" part of a desktop app's OAuth client JSON.
type clientSecret struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	AuthURI      string `json:"auth_uri"`
	TokenURI     string `json:"token_uri"`
}

// parseClientSecret reads the OAuth client JSON downloaded from the Google
// Cloud console. Only desktop app clients ("installed") can use the loopback
// redirect.
func parseClientSecret(data []byte) (clientSecret, error) {
	var f struct {
		Installed *clientSecret   `json:"installed"`
		Web       json.RawMessage `json:"web"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return clientSecret{}, errors.New("OAuth クライアントの JSON を解釈できません。Google Cloud コンソールからダウンロードした JSON を渡してください")
	}
	if f.Installed == nil {
		if f.Web != nil {
			return clientSecret{}, errors.New("ウェブ アプリケーションのクライアントは使えません。種類が「デスクトップ アプリ」の OAuth クライアントを作ってください")
		}
		return clientSecret{}, errors.New(`OAuth クライアントの JSON に "installed" がありません。種類が「デスクトップ アプリ」の OAuth クライアントの JSON を渡してください`)
	}
	c := *f.Installed
	if c.ClientID == "" || c.ClientSecret == "" {
		return clientSecret{}, errors.New("OAuth クライアントの JSON に client_id か client_secret がありません。クライアントを作った直後にダウンロードした JSON を渡してください")
	}
	if c.AuthURI == "" {
		c.AuthURI = "https://accounts.google.com/o/oauth2/auth"
	}
	if c.TokenURI == "" {
		c.TokenURI = "https://oauth2.googleapis.com/token"
	}
	return c, nil
}

// mergeScopes returns drive.file followed by the comma-separated extra scopes,
// without duplicates.
func mergeScopes(extra string) []string {
	out := []string{defaultScope}
	seen := map[string]bool{defaultScope: true}
	for s := range strings.SplitSeq(extra, ",") {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func newState() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// callbackResult is what the loopback redirect delivered.
type callbackResult struct {
	code string
	err  error
}

// callbackHandler accepts one redirect whose state matches and sends its
// authorization code, or the reason it failed, to results. Requests with a
// wrong state are refused and do not end the wait, so a stray request cannot
// cancel the login.
func callbackHandler(state string, results chan<- callbackResult) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if q.Get("state") != state {
			http.Error(w, "state が一致しません。認可をやり直してください。", http.StatusBadRequest)
			return
		}
		var res callbackResult
		switch {
		case q.Get("error") != "":
			res.err = fmt.Errorf("認可が拒否されました（%s）", q.Get("error"))
		case q.Get("code") == "":
			res.err = errors.New("リダイレクトに認可コードがありません")
		default:
			res.code = q.Get("code")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if res.err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, "<p>%s</p>", html.EscapeString(res.err.Error()))
		} else {
			_, _ = fmt.Fprint(w, "<p>認可が終わりました。このタブは閉じてかまいません。</p>")
		}
		select {
		case results <- res:
		default: // A result has already been delivered.
		}
	})
}

// authorize runs the authorization code flow with PKCE (S256) and state,
// receiving the redirect on ln. open, if not nil, opens the authorization URL
// in a browser; the URL is always written to stderr.
func authorize(ctx context.Context, c clientSecret, scopes []string, ln net.Listener, open func(string) error, stderr io.Writer) (*oauth2.Token, error) {
	conf := &oauth2.Config{
		ClientID:     c.ClientID,
		ClientSecret: c.ClientSecret,
		Endpoint:     oauth2.Endpoint{AuthURL: c.AuthURI, TokenURL: c.TokenURI, AuthStyle: oauth2.AuthStyleInParams},
		RedirectURL:  "http://" + ln.Addr().String() + "/",
		Scopes:       scopes,
	}
	state, err := newState()
	if err != nil {
		return nil, fmt.Errorf("state を作れません: %w", err)
	}
	verifier := oauth2.GenerateVerifier()
	// prompt=consent with offline access makes Google return a refresh token
	// even when the user has consented before.
	authURL := conf.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.ApprovalForce, oauth2.S256ChallengeOption(verifier))

	results := make(chan callbackResult, 1)
	srv := &http.Server{Handler: callbackHandler(state, results), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	_, _ = fmt.Fprintf(stderr, "ブラウザで次の URL を開き、同意してください:\n\n  %s\n\n", authURL)
	if open != nil {
		if err := open(authURL); err != nil {
			_, _ = fmt.Fprintln(stderr, "ブラウザを自動で開けませんでした。上の URL を手で開いてください。")
		}
	}

	var res callbackResult
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res = <-results:
	}
	if res.err != nil {
		return nil, res.err
	}

	tok, err := conf.Exchange(ctx, res.code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, exchangeError(err)
	}
	if tok.RefreshToken == "" {
		return nil, errors.New("refresh token が返りませんでした。https://myaccount.google.com/connections でこのアプリへのアクセスを削除してから、やり直してください")
	}
	return tok, nil
}

// exchangeError describes a failed token exchange without the response body
// or anything else that could carry a secret.
func exchangeError(err error) error {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		msg := re.ErrorCode
		if msg == "" && re.Response != nil {
			msg = re.Response.Status
		}
		if re.ErrorDescription != "" {
			msg += ": " + re.ErrorDescription
		}
		return fmt.Errorf("トークンを受け取れませんでした（%s）", msg)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return err
	}
	return errors.New("トークンを受け取れませんでした（トークン エンドポイントに接続できません）")
}

// authorizedUser is the credentials JSON that Google client libraries and the
// provider read as "authorized_user".
type authorizedUser struct {
	Type         string `json:"type"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
}

func writeCredentials(w io.Writer, c clientSecret, tok *oauth2.Token) error {
	// One line, so it fits an environment variable or a secret as is.
	return json.NewEncoder(w).Encode(authorizedUser{
		Type:         "authorized_user",
		ClientID:     c.ClientID,
		ClientSecret: c.ClientSecret,
		RefreshToken: tok.RefreshToken,
	})
}
