# terraform-provider-googleforms

Google フォームを Terraform で管理する provider。フォームのタイトル・説明・設定・質問を `googleforms_form` リソース 1 つで宣言する。

- 質問の `item_id` と `question_id` を保ったまま更新するので、既存の回答と質問の対応が切れない
- 手でフォームを編集すると、次の `terraform plan` でドリフトとして出る
- フォームは Drive 上のファイルとして作られ、共有ドライブにも置ける
- 配布はローカルのみ（`dev_overrides`）。Terraform Registry には公開していない

```hcl
terraform {
  required_providers {
    googleforms = {
      source = "local/googleforms"
    }
  }
}

provider "googleforms" {}

resource "googleforms_form" "survey" {
  title = "参加者アンケート"

  items = [
    { key = "name", type = "short_answer", title = "お名前", required = true },
    { key = "rating", type = "radio", title = "満足度", options = ["良い", "普通", "悪い"] },
  ]
}
```

全項目を使った例は [examples/main.tf](examples/main.tf) にある。

## 認証

個人の Google アカウントで使う手順。自分の Google Cloud プロジェクトに OAuth クライアントを作り、そのクライアントで自分のアカウントを認可する。どれも最初の一度だけでよい。

1. Google Cloud プロジェクトと OAuth クライアントを作る（同意画面は個人モード）
2. プロジェクトで Google Forms API と Google Drive API を有効にする
3. `googleforms-login` でログインし、資格情報 JSON を作る
4. 資格情報を手元では環境変数か `credentials` に、CI では Secret に置く
5. `terraform plan` / `apply` する

### 1. プロジェクトと OAuth クライアントを作る（個人モード）

1. Google Cloud コンソールの個人モードの開始ページ（[console.cloud.google.com/auth/overview/personal](https://console.cloud.google.com/auth/overview/personal)）を開く
2. プロジェクトを選ぶ。個人モードのプロジェクトがまだ無ければ、続けると新しく作られる（既定の名前は `personal-mode-app`）
3. アプリケーションの種類に「デスクトップ アプリ」（Desktop app）を選び、利用規約に同意して続ける
4. 作成後のダイアログで「JSON をダウンロード」する。ダイアログを閉じるとクライアント シークレットは二度と表示されないので、ここで必ず保存する

個人モードには次の性質がある（[公式の説明](https://support.google.com/cloud/answer/15549945)）。

- 認可できるのは、アプリを作った本人の Google アカウント 1 つだけ。ほかのアカウントでは `client_user_mismatch` のエラーになる
- OAuth アプリの審査（検証）が要らず、「未確認のアプリ」の画面も出ない
- 「テスト」状態の外部アプリにある、リフレッシュトークンの 7 日での失効とユーザー数の上限がかからない
- 一度個人モードにしたプロジェクトは、外部（External）や内部（Internal）に変えられない。ほかの人にも使わせたくなったら、別のプロジェクトを作る

Workspace の組織に属するアカウントでは、組織の管理者の設定によって認可が止められることがある。

### 2. API を有効にする

1 で選んだプロジェクトの「API とサービス」→「ライブラリ」で、次の 2 つを有効にする。

- Google Forms API
- Google Drive API

### 3. `googleforms-login` でログインする

[cmd/googleforms-login](cmd/googleforms-login) は、1 で落とした OAuth クライアントの JSON で認可し、リフレッシュトークン入りの資格情報 JSON（`type` が `authorized_user`）を標準出力に出す。gcloud は使わない。

```sh
go install github.com/rin2yh/terraform-provider-googleforms/cmd/googleforms-login@latest
mkdir -p ~/.config/googleforms
(umask 077; googleforms-login --client-secret-file=/path/to/client_secret.json > ~/.config/googleforms/credentials.json)
```

ブラウザが開くので、1 のプロジェクトを作ったアカウントで同意する。案内と認可 URL は標準エラーに、資格情報だけが標準出力に出る。

| フラグ | 既定 | 説明 |
| --- | --- | --- |
| `--client-secret-file` | （必須） | デスクトップ アプリの OAuth クライアントの JSON |
| `--scopes` | なし | `drive.file` に足すスコープ。カンマ区切り（例: `https://www.googleapis.com/auth/drive`） |
| `--no-browser` | `false` | ブラウザを自動で開かない。標準エラーに出た URL を手で開く |
| `--timeout` | `5m` | ブラウザでの同意を待つ時間 |

既定のスコープは `drive.file` だけ。`drive` が要る場合（「[リソースごとに要る権限](#リソースごとに要る権限)」）は `--scopes` で足し、provider の `scopes` にも同じものを書く。`--scopes` で足したスコープは、プロジェクトの「データアクセス」にも足しておく。

出力した資格情報には秘密の値（クライアント シークレットとリフレッシュトークン）が入る。リポジトリに置かず、ログにも貼らない。

### 4. 資格情報を置く

provider は資格情報を次の順に探す。

1. provider の `credentials`（JSON のパスか中身）
2. 環境変数 `GOOGLEFORMS_CREDENTIALS`（JSON のパスか中身）
3. Application Default Credentials（ADC）。`gcloud auth application-default login` で作った ADC で動かしていたなら、その道も残っている

手元では環境変数で渡すのが手早い。

```sh
export GOOGLEFORMS_CREDENTIALS=~/.config/googleforms/credentials.json
```

provider の設定は空のままでよい。

```hcl
provider "googleforms" {}
```

CI（GitHub Actions）では、Environment の Secret `GOOGLEFORMS_CREDENTIALS` に入れる。`googleforms-login` の出力を `gh secret set` へそのままパイプで渡せば、ファイルに残らない。

```sh
googleforms-login --client-secret-file=/path/to/client_secret.json \
  | gh secret set GOOGLEFORMS_CREDENTIALS --env production
```

PR の plan 用の Environment（`plan`）には、同じコマンドをもう一度実行して別のトークンを作り、そちらを入れる。同じ OAuth クライアント・同じアカウントで作ったトークンなので同じフォームに届き、漏れたときは `plan` の分だけ取り消せる。

```sh
googleforms-login --client-secret-file=/path/to/client_secret.json \
  | gh secret set GOOGLEFORMS_CREDENTIALS --env plan
```

手元と CI では、同じ OAuth クライアントで作った資格情報を使う。`drive.file` で触れるのは、同じ OAuth クライアントで作ったファイルだけなので、別のクライアント（たとえば gcloud 既定のクライアント）で作った資格情報からは、もう片方で作ったフォームが見えない。

ワークフローの例と Environment・Secret の作り方は [examples/github-actions](examples/github-actions/README.md) にある。

### 5. plan / apply

provider のバイナリを入れて `dev_overrides` を設定し（「[ビルドとインストール](#ビルドとインストール)」）、plan から始める。

```sh
mise exec -- terraform -chdir=examples plan
```

## リソースごとに要る権限

既定のスコープは `drive.file` だけ。`drive.file` で触れるのは、同じ OAuth クライアントで作ったファイルだけになる。provider が作ったフォームの作成・更新・削除は既定のままでできる。それ以外のファイルやフォルダに触るときだけ `scopes` に `https://www.googleapis.com/auth/drive` を足す。

| 操作 | `drive.file`（既定） | `drive` を足したとき |
| --- | --- | --- |
| フォームを作る・質問や設定を更新する・ゴミ箱へ移す | できる | できる |
| provider が作ったフォームを改名する（`document_title`） | できる | できる |
| 既存のフォームを import する | できない | できる |
| 手で作ったフォルダ（既存のフォルダ）を `folder_id` に指定して置く・移す | できない | できる |
| 共有ドライブに置く | できない | できる |
| 別の OAuth クライアントの資格情報で作ったフォームを扱う | できない | できる |

`drive` を足すと、そのアカウントの Drive のすべてのファイルに届く。要るときだけ足す。

### `drive` を足すとき

1. `googleforms-login` を `--scopes` 付きで実行し直して資格情報を作り直す

   ```sh
   (umask 077; googleforms-login --client-secret-file=/path/to/client_secret.json \
     --scopes=https://www.googleapis.com/auth/drive > ~/.config/googleforms/credentials.json)
   ```

2. provider の `scopes` に `drive` を書く

   ```hcl
   provider "googleforms" {
     scopes = [
       "https://www.googleapis.com/auth/drive.file",
       "https://www.googleapis.com/auth/drive",
     ]
   }
   ```

`drive` は Google の区分では制限付き（restricted）スコープにあたる。個人モードのアプリは審査が要らないと公式に書かれているが、制限付きスコープでも審査なしで通るかは確かめていない。

### Drive が 403 / 404 を返したとき

`drive.file` では、ほかの OAuth クライアントで作ったフォームや手で作ったフォルダが Drive から見えない（403 か 404 になる）。そのとき provider は次のように振る舞う。

- **読み取り（plan・refresh・import）**: フォームの有無は Forms API だけで判断する。Drive の置き場所が読めないときは、`folder_id` と `drive_id` を前回の値のまま保ち、「`drive` を足す」よう警告を出す。処理は止めない
- **削除**: Drive がゴミ箱への移動を 404 で断ったら、Forms API でフォームの有無を確かめる。フォームがもう無ければ警告だけ出して削除済みとする。残っていれば「`drive` を足す」よう求めるエラーにする（state からは消さない）。403 のときも同じ説明付きのエラーになる
- **移動（`folder_id`）**: 置き場所の取得や移動が 403 / 404 で失敗したら、エラーにする。`scopes` に `drive` がなければ「`drive` を足す」旨の説明を付ける
- **改名（`document_title`）**: Drive の改名が 403 / 404 で失敗したら、エラーにする。`scopes` に `drive` がなければ「`drive` を足す」旨の説明を付ける

## Workspace（共有ドライブで実運用）

Workspace の組織では、サービスアカウントにドメイン全体の委任を与えて利用者になりすます（`impersonate_user`）方法も使える。フォームは共有ドライブに置くので `drive` が要る。個人の Gmail アカウントには勧めない（なりすましができず、サービスアカウント自身の Drive には容量が無い）。

1. Google Cloud プロジェクトで Google Forms API と Google Drive API を有効にする
2. サービスアカウントを作り、鍵（JSON）を発行する
3. サービスアカウントの「クライアント ID」（数字）を控える
4. Workspace の管理コンソールで「セキュリティ」→「API の制御」→「ドメイン全体の委任」を開き、そのクライアント ID に次のスコープを登録する
   - `https://www.googleapis.com/auth/drive.file`
   - `https://www.googleapis.com/auth/drive`
5. なりすます利用者（`impersonate_user`）を、フォームを置く共有ドライブのメンバーにする。権限は「コンテンツ管理者」以上にする（ゴミ箱への移動とフォルダ間の移動に要る）

```hcl
provider "googleforms" {
  credentials      = "/path/to/service-account.json"
  impersonate_user = "forms-bot@example.com"
  scopes = [
    "https://www.googleapis.com/auth/drive.file",
    "https://www.googleapis.com/auth/drive",
  ]
}
```

フォームの持ち主は `impersonate_user` になる。鍵は `credentials` の代わりに `GOOGLEFORMS_CREDENTIALS` で渡してもよい。手元と CI では同じサービスアカウントを使う。

## provider の設定

| 属性 | 必須 | 説明 |
| --- | --- | --- |
| `credentials` | 任意 | 資格情報 JSON のパスか JSON 本文。省略すると環境変数 `GOOGLEFORMS_CREDENTIALS`、それも無ければ ADC を使う。種類（`type`）は `authorized_user`、`service_account`、`impersonated_service_account`、`external_account` のどれか |
| `impersonate_user` | 任意 | Workspace のドメイン全体の委任でなりすます利用者のメールアドレス。資格情報がサービスアカウント鍵でないとエラーになる |
| `scopes` | 任意 | OAuth スコープのリスト（1 つ以上）。既定は `drive.file` だけ。`drive` を足す場合は「[リソースごとに要る権限](#リソースごとに要る権限)」を見る |

どの属性も空文字は書けない。使わないときは属性ごと省く。

## ビルドとインストール

Go が要る（バージョンは [go.mod](go.mod) を見る）。Terraform と golangci-lint は [mise](https://mise.jdx.dev/) で入れる。版は [mise.toml](mise.toml) で固定している。

```sh
mise install   # mise.toml の版の terraform と golangci-lint を入れる
mise run install   # go install と同じ
```

バイナリは `$(go env GOBIN)`、空なら `$(go env GOPATH)/bin`（多くは `~/go/bin`）に入る。

Terraform にこのバイナリを使わせるには `dev_overrides` を設定する。[examples/provider-install/.terraformrc](examples/provider-install/.terraformrc) はひな形なので直接書き換えない。リポジトリの外へコピーし、パスを上の出力先に置き換えて、`TF_CLI_CONFIG_FILE` で指す。

```sh
mkdir -p ~/.config/googleforms
sed "s|/Users/<you>/go/bin|$(go env GOPATH)/bin|" \
  examples/provider-install/.terraformrc > ~/.config/googleforms/terraformrc
export TF_CLI_CONFIG_FILE=~/.config/googleforms/terraformrc
```

`GOBIN` を設定しているなら `$(go env GOPATH)/bin` を `$(go env GOBIN)` に替える。コピーした内容は次のようになる。

```hcl
provider_installation {
  dev_overrides {
    "local/googleforms" = "/Users/<you>/go/bin"
  }
  direct {}
}
```

plan の前に資格情報を置いておく（「[認証](#認証)」の 3 と 4）。資格情報が無いと plan は provider の設定の段階で失敗する。

`dev_overrides` を使うときは `terraform init` は要らない。`terraform plan` から始める。

詳しい手順は [examples/provider-install/README.md](examples/provider-install/README.md) を見る。

## `googleforms_form`

| 属性 | 種類 | 説明 |
| --- | --- | --- |
| `id` | 計算 | フォーム ID |
| `title` | 必須 | フォームのタイトル（回答者に見える） |
| `document_title` | 任意 | Drive 上のファイル名。変えると Drive でファイル名を変える（作り直さないので回答は残る）。Drive で手で改名すると、次の plan に update として出る |
| `description` | 任意 | フォームの説明 |
| `email_collection_type` | 任意 | `DO_NOT_COLLECT`（既定）、`VERIFIED`、`RESPONDER_INPUT` |
| `published` | 任意 | 公開するか。既定 `true` |
| `accepting_responses` | 任意 | 回答を受け付けるか。既定 `true`。`published = false` と `true` の組み合わせはエラー |
| `folder_id` | 任意 | 置き場所のフォルダ ID。後述 |
| `drive_id` | 計算 | 共有ドライブに置いているときの共有ドライブ ID |
| `responder_uri` | 計算 | 回答用の URL |
| `edit_uri` | 計算 | 編集用の URL |
| `items` | 必須 | 質問とセクションのリスト。並び順がそのままフォームの順になる |

`items` の各要素:

| 属性 | 種類 | 説明 |
| --- | --- | --- |
| `key` | 必須 | 項目を見分ける名前。フォーム内で一意 |
| `type` | 必須 | `short_answer`、`paragraph`、`radio`、`checkbox`、`dropdown`、`section` |
| `title` | 条件付き | 質問文、またはセクションの見出し。`section` 以外では必須、`section` では省略できる（既定 `""`） |
| `description` | 任意 | 補足の説明 |
| `required` | 任意 | 回答を必須にするか。`section` には書けない |
| `options` | 任意 | 選択肢。`radio`、`checkbox`、`dropdown` では必須 |
| `item_id` | 計算 | フォーム上の項目 ID |
| `question_id` | 計算 | 質問 ID（回答はこの ID に紐づく）。`section` では空 |

フォームを削除すると、Drive のゴミ箱へ移す。完全には消さないので、30 日以内なら Drive から戻せる。手でゴミ箱へ移したフォームは、次の plan で削除済みとして扱われ、作り直しになる。

## key の考え方

`key` は Terraform 側で項目を追いかけるための名前で、フォームには表示されない。provider は `key` を手がかりに前回の項目と今回の項目を対応づけ、`item_id` と `question_id` を保ったまま中身だけを更新する。

- タイトルや選択肢、並び順を変えても、`key` が同じなら同じ質問として更新される。既存の回答はそのまま残る
- `key` を変えると、古い項目を消して新しい項目を作る。回答との対応が切れるので、意図して質問を差し替えるとき以外は変えない
- `type` を変えた項目だけは作り直しになる
- フォームの画面で質問を足すと、次の plan では「config にない項目」として削除が出る。足したい質問は config に書く

## import

既存のフォームを取り込むには、フォーム ID（編集 URL の `/forms/d/<ここ>/edit`）を渡す。provider が作っていないフォームを読むので、`scopes` に `drive` が要る（「[リソースごとに要る権限](#リソースごとに要る権限)」）。

```sh
terraform import googleforms_form.survey <フォームID>
```

import した直後の `key` には各項目の `item_id` が入る。config の `key` も最初は `item_id` のまま書くこと。ここで別の名前に書き換えると、全項目が作り直しになり回答との対応が切れる。

```sh
terraform state show googleforms_form.survey   # item_id を確かめて config に写す
```

## folder_id と共有ドライブ

- `folder_id` を書くと、作ったフォームをそのフォルダへ移す。共有ドライブのフォルダ ID（共有ドライブ直下なら共有ドライブ ID）も指定できる
- 手で作ったフォルダや共有ドライブへ置くには、`scopes` に `drive` が要る
- `folder_id` を変えるとフォームを移動する。作り直しにはならない
- My Drive 直下に置くなら `folder_id` を書かない。`"root"` は指定できない
- config から `folder_id` を消しても、フォームは今の場所に残る。My Drive へは戻らない
- 共有ドライブに置いているあいだは `drive_id` に共有ドライブ ID が入る
- Drive API はすべて `supportsAllDrives=true` で呼ぶ

## 既知の制約

「その他」の選択肢、セクションへの移動（go-to）、画像、採点、画像付き質問を含むフォームは、読み取り時にエラーになる（回答データを壊さないため）。こうしたフォームは import もできない。

既定の公開状態は API の版によって違うため、provider は作成後に必ず公開設定を明示的に呼ぶ。

次の点は実アカウントで確かめていない。

- 項目は目標の位置へ直接 `createItem` する。`createItem` に index=N（末尾）を渡したとき API が受け付けるかは確かめていない
- `updateItem` の更新マスクをどこまで細かく指定すべきかは確かめていない
- レガシーフォーム（公開設定の仕組みが入る前のフォーム）では公開設定を変えられない
- 共有ドライブから My Drive への移動は、組織のポリシーで失敗することがある
- My Drive へのファイル作成を禁じるポリシーがあると、フォームの作成自体が失敗する
- フォームは作成直後に一度 My Drive に置かれ、そのあと `folder_id` へ移される
- 項目の更新（`batchUpdate`）と公開設定は別の呼び出しになる。間で失敗すると、片方だけ反映された状態が残る

## 開発

```sh
mise install       # mise.toml の版の terraform と golangci-lint を入れる
mise run build     # ./terraform-provider-googleforms を作る
mise run test      # go test ./...
mise run vet       # go vet ./...
mise run lint      # golangci-lint run
mise run fmt       # golangci-lint fmt
```

タスクは [mise.toml](mise.toml) の `[tasks]` に書いてある。`mise tasks` で一覧を出せる。`lint` と `fmt` は mise.toml で固定した版の `golangci-lint` を使う。
