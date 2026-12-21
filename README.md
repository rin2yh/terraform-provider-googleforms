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

plan の前に認証を済ませておく。個人アカウントなら ADC を作る（手順は「[認証](#認証)」を見る）。ADC が無いと plan は provider の設定の段階で失敗する。

`dev_overrides` を使うときは `terraform init` は要らない。`terraform plan` から始める。

```sh
mise exec -- terraform -chdir=examples plan
```

詳しい手順は [examples/provider-install/README.md](examples/provider-install/README.md) を見る。

## provider の設定

| 属性 | 必須 | 説明 |
| --- | --- | --- |
| `credentials` | 任意 | 資格情報 JSON（サービスアカウント鍵など）のパスか JSON 本文。省略すると Application Default Credentials（ADC）を使う。種類（`type`）は `service_account`、`authorized_user`、`impersonated_service_account`、`external_account` のどれか |
| `impersonate_user` | 任意 | Workspace のドメイン全体の委任でなりすます利用者のメールアドレス。資格情報（`credentials`、省略時は ADC のファイル）がサービスアカウント鍵でないとエラーになる |
| `scopes` | 任意 | OAuth スコープのリスト（1 つ以上）。既定は `forms.body` と `drive.file`（最小権限）。後述の場合は `drive` を足す |

どの属性も空文字は書けない。使わないときは属性ごと省く。

## 認証

用途によって 2 つに分ける。

- **個人アカウント（動作確認）**: ADC で自分として動かす。フォームは My Drive に置く
- **Workspace（実運用）**: サービスアカウントにドメイン全体の委任を与え、利用者になりすます。フォームは共有ドライブに置く

個人アカウントで作ったフォームは、外部共有を禁止している共有ドライブには入れられない。動作確認は My Drive で、実運用は SA 委任で、と分けること。

### スコープ: `drive.file` と `drive`

既定のスコープは `forms.body` と `drive.file`。`drive.file` で触れるのは、同じ OAuth クライアント（資格情報）で作ったファイルだけになる。`drive.file` の付与は OAuth クライアント単位なので、ほかの資格情報で作ったファイルは Drive 側から 404 に見える。個人の試験は既定のままでよい。

次の場合は `scopes` に `https://www.googleapis.com/auth/drive` を足す。

- 共有ドライブで運用する（`folder_id` で共有ドライブや既存のフォルダへ移す）
- 手で作ったフォームを import する
- 作成時と別の資格情報で扱う

```hcl
provider "googleforms" {
  scopes = [
    "https://www.googleapis.com/auth/forms.body",
    "https://www.googleapis.com/auth/drive",
  ]
}
```

`drive` は制限付き（restricted）スコープ。個人は自前の OAuth クライアントのデータアクセスに、Workspace はドメイン全体の委任に `drive` を足す（それぞれ下に書く）。

### Drive が 403 / 404 を返したとき

`drive.file` では、ほかの資格情報で作ったフォームが Drive から見えない（403 か 404 になる）。Forms API では読めても、Drive の操作だけが失敗することがある。そのとき provider は次のように振る舞う。

- **読み取り（plan・refresh・import）**: フォームの有無は Forms API だけで判断する。Drive の置き場所が読めないときは、`folder_id` と `drive_id` を前回の値のまま保ち、「`drive` を足す」よう警告を出す。処理は止めない
- **削除**: Drive がゴミ箱への移動を 404 で断ったら、Forms API でフォームの有無を確かめる。フォームがもう無ければ警告だけ出して削除済みとする。残っていれば「`drive` を足す」よう求めるエラーにする（state からは消さない）。403 のときも同じ説明付きのエラーになる
- **移動（`folder_id`）**: 置き場所の取得や移動が 403 / 404 で失敗したら、エラーにする。`scopes` に `drive` がなければ「`drive` を足す」旨の説明を付ける
- **改名（`document_title`）**: Drive の改名が 403 / 404 で失敗したら、エラーにする。`scopes` に `drive` がなければ「`drive` を足す」旨の説明を付ける

### 個人アカウント（My Drive で動作確認）

ADC（Application Default Credentials）を自前の OAuth クライアントで作る。gcloud 既定のクライアントに Forms や Drive のスコープを求めると、「このアプリはブロックされます」（`This app is blocked` / `Access blocked: Authorization Error`）で拒否される。Google Cloud 外のスコープを使うときは、自前の OAuth クライアント ID を `--client-id-file` で渡すよう公式に案内されている（[ADC のトラブルシューティング](https://cloud.google.com/docs/authentication/troubleshoot-adc)）。

#### 1. API を有効にする

Google Cloud コンソールでプロジェクトを選び（なければ作り）、Google Forms API と Google Drive API を有効にする。

#### 2. Google Auth Platform を設定する

コンソールのメニューから「Google Auth Platform」を開く。画面は「ブランディング（Branding）」「対象（Audience）」「クライアント（Clients）」「データアクセス（Data Access）」などに分かれている。

1. 「ブランディング」を開く。未設定なら「Get started」（開始）を押し、次を入れて作成する
   - アプリ情報: アプリ名と、ユーザーサポートのメールアドレス
   - 対象（Audience）: 「外部（External）」。Workspace の組織内だけで使うなら「内部（Internal）」でもよい
   - 連絡先: 自分のメールアドレス
   - Google API サービスのユーザーデータに関するポリシーに同意する
2. 「対象」を開く。公開ステータス（Publishing status）は「Testing」のままにし、「Publish app」は押さない。「Test users」の「Add users」で自分のアカウントを足して保存する
3. 「データアクセス」を開き、「Add or remove scopes」で次のスコープを足して保存する。一覧に出ないときは、ダイアログの手入力欄（Manually add scopes）に URL を貼る
   - `https://www.googleapis.com/auth/forms.body`
   - `https://www.googleapis.com/auth/drive.file`
   - `drive` を使うなら `https://www.googleapis.com/auth/drive` も（後述）

テスト中のアプリには制約がある。テストユーザーは 100 人まで。テストユーザーの同意（リフレッシュトークンを含む）は同意から 7 日で切れるので、そのたびに手順 4 の login をやり直す。

#### 3. OAuth クライアントを作る

1. 「クライアント」を開き、「Create client」を押す
2. アプリケーションの種類（Application type）に「Desktop app」を選び、名前を付けて作成する
3. 作成直後に、クライアント シークレットを含む JSON をダウンロードする。シークレットの全体を見られるのは作成時だけで、あとからは末尾 4 文字しか表示されない

ダウンロードした JSON は秘密情報なので、リポジトリの外（例: `~/.config/googleforms/client_secret.json`）に置く。リポジトリの [.gitignore](.gitignore) は `*.json` と `client_secret*` を無視するが、それに頼らず中に置かない。

#### 4. ADC を作る

```sh
gcloud auth application-default login \
  --client-id-file="$HOME/.config/googleforms/client_secret.json" \
  --scopes=https://www.googleapis.com/auth/forms.body,https://www.googleapis.com/auth/drive.file,https://www.googleapis.com/auth/cloud-platform
```

- `cloud-platform` は外せない。`--scopes` に含めないと、gcloud が「scope is required but not requested」で止まる
- `--scopes` は既定のスコープの一覧を置き換える。要るものはすべて並べる
- ブラウザで同意画面が開く。テスト中のアプリなので、同意の前に、未確認のアプリだという警告が出る。自分で作ったクライアントであることを確かめ、画面の案内に従って先へ進み、スコープに同意する
- ADC は `~/.config/gcloud/application_default_credentials.json` に書かれ、それまでの ADC は上書きされる。中にリフレッシュトークンが入るので人に渡さない
- 環境変数 `GOOGLE_APPLICATION_CREDENTIALS` は設定しない。設定すると、こちらの ADC より優先される。ダウンロードしたクライアント JSON はそこに指定できない（資格情報ではない）

#### 5. quota project

`--client-id-file` を使うと、gcloud は ADC に quota project を書かない。そのときの課金と割り当ては、OAuth クライアントを持つプロジェクト（手順 1 で API を有効にしたプロジェクト）に付く。ふつうはこのままでよい。

API の呼び出しで quota project が未設定だというエラーが出たら、Forms API と Drive API を有効にしたプロジェクトを quota project に設定する。自分のアカウントにそのプロジェクトの `serviceusage.services.use` 権限（Service Usage Consumer ロールに含まれる）が要る。

```sh
gcloud auth application-default set-quota-project <PROJECT>
```

provider は ADC ファイル（または `credentials`）の `quota_project_id` を quota project として送る。環境変数 `GOOGLE_CLOUD_QUOTA_PROJECT` を設定すると、そちらが優先される。

#### 6. provider の設定

既定のスコープなら、provider の設定は空でよい。

```hcl
provider "googleforms" {}
```

`drive.file` の付与は OAuth クライアント単位なので、別のクライアント（たとえば以前の gcloud 既定のクライアント）で作ったフォームは、このクライアントの ADC からは Drive 側で見えない。

#### `drive` を足すとき

`drive` は制限付き（restricted）スコープで、Google の確認（審査）を通していないアプリでは、テストユーザーとして自分で使う範囲にとどまる。

1. 「データアクセス」に `https://www.googleapis.com/auth/drive` を足す
2. `--scopes` に `drive` を足して ADC を作り直す

   ```sh
   gcloud auth application-default login \
     --client-id-file="$HOME/.config/googleforms/client_secret.json" \
     --scopes=https://www.googleapis.com/auth/forms.body,https://www.googleapis.com/auth/drive,https://www.googleapis.com/auth/cloud-platform
   ```

3. provider の `scopes` に `drive` を足す（上の例）

### Workspace（共有ドライブで実運用）

共有ドライブで運用するので `drive` が要る。

1. Google Cloud プロジェクトで Google Forms API と Google Drive API を有効にする
2. サービスアカウントを作り、鍵（JSON）を発行する
3. サービスアカウントの「クライアント ID」（数字）を控える
4. Workspace の管理コンソールで「セキュリティ」→「API の制御」→「ドメイン全体の委任」を開き、そのクライアント ID に次のスコープを登録する
   - `https://www.googleapis.com/auth/forms.body`
   - `https://www.googleapis.com/auth/drive`
5. なりすます利用者（`impersonate_user`）を、フォームを置く共有ドライブのメンバーにする。権限は「コンテンツ管理者」以上にする（ゴミ箱への移動とフォルダ間の移動に要る）

```hcl
provider "googleforms" {
  credentials      = "/path/to/service-account.json"
  impersonate_user = "forms-bot@example.com"
  scopes = [
    "https://www.googleapis.com/auth/forms.body",
    "https://www.googleapis.com/auth/drive",
  ]
}
```

フォームの持ち主は `impersonate_user` になる。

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

既存のフォームを取り込むには、フォーム ID（編集 URL の `/forms/d/<ここ>/edit`）を渡す。

```sh
terraform import googleforms_form.survey <フォームID>
```

import した直後の `key` には各項目の `item_id` が入る。config の `key` も最初は `item_id` のまま書くこと。ここで別の名前に書き換えると、全項目が作り直しになり回答との対応が切れる。

```sh
terraform state show googleforms_form.survey   # item_id を確かめて config に写す
```

## folder_id と共有ドライブ

- `folder_id` を書くと、作ったフォームをそのフォルダへ移す。共有ドライブのフォルダ ID（共有ドライブ直下なら共有ドライブ ID）も指定できる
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
