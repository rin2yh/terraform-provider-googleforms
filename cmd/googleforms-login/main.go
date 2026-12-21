// Command googleforms-login authorizes the googleforms provider with your own
// OAuth client and prints an authorized_user credentials JSON.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"time"
)

const usage = `googleforms-login: 自分の OAuth クライアントで認可し、provider に渡す資格情報を出す。

使い方:
  googleforms-login --client-secret-file=client_secret.json [--scopes=...] > credentials.json

Google Cloud で作った「デスクトップ アプリ」の OAuth クライアントの JSON を渡す。
ブラウザで同意すると、標準出力に refresh token 入りの authorized_user JSON
（type, client_id, client_secret, refresh_token）を出す。これは provider の
credentials か環境変数 GOOGLEFORMS_CREDENTIALS にそのまま渡せる。
gh secret set にもパイプで渡せる:

  googleforms-login --client-secret-file=client_secret.json | gh secret set GOOGLEFORMS_CREDENTIALS

標準出力には資格情報だけを出す。案内と認可 URL は標準エラーに出る。
出力には秘密の値が入るので、ファイルに残すときは扱いに注意し、リポジトリに置かない。

既定のスコープは https://www.googleapis.com/auth/drive.file だけ。
--scopes で足したスコープは、OAuth クライアントのプロジェクトのデータアクセスにも足しておく。

フラグ:
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
	default:
		fmt.Fprintln(os.Stderr, "googleforms-login:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("googleforms-login", flag.ContinueOnError)
	fs.SetOutput(stderr)
	secretFile := fs.String("client-secret-file", "", "デスクトップ アプリの OAuth クライアントの JSON（必須）")
	scopes := fs.String("scopes", "", "drive.file に足すスコープ。カンマ区切り（例: https://www.googleapis.com/auth/drive）")
	noBrowser := fs.Bool("no-browser", false, "ブラウザを自動で開かない。標準エラーの URL を手で開く")
	timeout := fs.Duration("timeout", 5*time.Minute, "ブラウザでの同意を待つ時間")
	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, usage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("余分な引数があります: %s", strings.Join(fs.Args(), " "))
	}
	if *secretFile == "" {
		fs.Usage()
		return errors.New("--client-secret-file を指定してください")
	}

	data, err := os.ReadFile(*secretFile)
	if err != nil {
		return fmt.Errorf("OAuth クライアントの JSON を読めません: %w", err)
	}
	client, err := parseClientSecret(data)
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("リダイレクトを受けるポートを開けません: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	open := openBrowser
	if *noBrowser {
		open = nil
	}
	tok, err := authorize(ctx, client, mergeScopes(*scopes), ln, open, stderr)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%s 待っても同意が終わりませんでした", *timeout)
		}
		return err
	}
	return writeCredentials(stdout, client, tok)
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}
