# GitHub Actions で plan と apply を回す

フォームの `.tf` を置いたリポジトリで、PR では `terraform plan` を流して結果を見られるようにし、main に入ったら承認を待って `terraform apply` する例。

- [terraform.yml](./terraform.yml): ワークフロー本体

この provider は Terraform Registry に出していないので、ワークフローの中で `go install` してから `dev_overrides` で使わせている（手元の手順と同じ。[provider-install](../provider-install/README.md) を見る）。

## 置き方

1. [terraform.yml](./terraform.yml) を利用者のリポジトリの `.github/workflows/terraform.yml` にコピーする
2. 冒頭の `env` を合わせる
   - `TF_DIR`: `.tf` を置いたディレクトリ
   - `TERRAFORM_VERSION`: 手元で使っている版
   - `PROVIDER_REF`: provider の版。コミット SHA かタグで固定する（`main` のままだと、知らないうちに挙動が変わる）
3. `.tf` に backend を書く（下の「state の置き場所」）
4. GitHub に Environment と Secret を作る（下の「Environment と Secret」）

アクションはコミット SHA で固定し、行末のコメントに版名を添えている。上げるときは SHA とコメントを一緒に書き換える。

## 動き

| きっかけ | ジョブ | すること | Environment |
| --- | --- | --- | --- |
| main 向けの PR | `plan` | `fmt -check`、`init`、`validate`、`plan`。plan の結果をジョブのサマリーに出す | `plan` |
| main への push | `apply` | 承認を待ってから `init`、`plan`、`apply` | `production` |

- plan の結果は、PR の「Checks」からワークフローの実行を開き、Summary で見る。PR にコメントは書かないので、`pull-requests: write` は要らない。どのジョブも権限は `contents: read` だけ
- フォークからの PR では `plan` ジョブを流さない（Secret が渡らないため）
- `apply` は承認されてから始まり、その時点の main で plan し直して apply する。承認者は PR の plan を見て判断し、apply のサマリーで実際に当てた差分を確かめる
- `apply` は `concurrency` で 1 つずつ流す。PR の plan は state をロックしない（`-lock=false`）ので、apply を待たせない

## Environment と Secret

リポジトリの Settings → Environments で 2 つ作る。

### `production`（apply 用）

1. 「Required reviewers」に承認する人を入れる。「Prevent self-review」も付けておくと、push した本人だけでは通せない
2. 「Deployment branches and tags」を「Selected branches and tags」にし、`main` だけを許す。これで PR のブランチからはこの環境の Secret に届かない
3. 「Environment secrets」に `GOOGLEFORMS_CREDENTIALS` を足す。値の作り方は下の「資格情報」

### `plan`（PR の plan 用）

1. 保護規則は付けない（PR のたびに承認を求めないため）
2. 「Environment secrets」に `GOOGLEFORMS_CREDENTIALS` を足す

PR のワークフローは PR のブランチ側のファイルで動く。リポジトリに書き込める人なら、ワークフローを書き換えて `plan` 環境の Secret を読み出せる。`plan` には `production` と別のトークンを入れておくと、漏れたときに `plan` の分だけ取り消せる（同じ OAuth クライアント・同じアカウントで作ったトークンを使う）。

Secret は環境変数 `GOOGLEFORMS_CREDENTIALS` として provider に渡すだけで、ファイルには書き出さない。provider は `credentials` が空のとき、この環境変数（JSON の中身かファイルのパス）を読む。`.tf` の provider ブロックには `credentials` を書かない。

```hcl
provider "googleforms" {}
```

## 資格情報

### 手元と CI で同じ OAuth クライアントのトークンを使う

既定のスコープ `drive.file` で触れるのは、作ったときと同じアプリから扱うファイルに限られる。別の OAuth クライアントのトークンからは、そのフォームが Drive 上で 404 に見えることがある。手元で作ったフォームを CI で更新・削除する（またはその逆）なら、手元の資格情報と CI の Secret は同じ OAuth クライアントから作る。

### Secret を作る

OAuth 同意画面を個人モードで作ったプロジェクトで、「デスクトップ アプリ」の OAuth クライアントを作り、その JSON を `googleforms-login` に渡す。標準出力に出る資格情報 JSON（`type` が `authorized_user`）を、そのまま `gh secret set` にパイプで渡す。ファイルには残さない。

```sh
googleforms-login --client-secret-file=/path/to/client_secret.json \
  | gh secret set GOOGLEFORMS_CREDENTIALS --env production
```

`plan` 環境の Secret は、同じコマンドをもう一度実行して別のトークンを作り、`--env plan` で入れる。

```sh
googleforms-login --client-secret-file=/path/to/client_secret.json \
  | gh secret set GOOGLEFORMS_CREDENTIALS --env plan
```

OAuth クライアントの作り方と `googleforms-login` の入れ方は、[README の「認証」](../../README.md#認証) を見る。

### 秘密の値を置かない

資格情報 JSON、リフレッシュトークン、サービスアカウント鍵は、リポジトリ・ワークフロー・`.tf` のどこにも書かない。Secret にだけ置く。

## state の置き場所

CI のランナーには手元の `terraform.tfstate` が無い。backend を書かずに流すと、毎回 state が空の状態から plan し、apply のたびに同じフォームを新しく作ってしまう。ワークフローは `init` のあとで backend の有無を確かめ、無ければ止める。

手元と CI で同じ state を読むよう、リモートの backend を書く。どれを使うかは利用者が選ぶ。

- **GCS**: Google Cloud のバケットに置く。ロックも効く。CI から GCS に触るための Google Cloud の認証（Workload Identity 連携など）が別に要り、ワークフローの `init` の前にその手順を足す（`id-token: write` の権限も要る）

  ```hcl
  terraform {
    backend "gcs" {
      bucket = "<バケット名>"
      prefix = "googleforms"
    }
  }
  ```

- **HCP Terraform などのリモート backend**: `cloud` ブロックか `backend "remote"` を書き、API トークンを Secret に入れて `TF_TOKEN_app_terraform_io` などで渡す。実行モードは「Local」にする（provider をランナーで `dev_overrides` から読ませるため）

手元の state をすでに持っているなら、backend を書いてから手元で `terraform init -migrate-state` を実行し、state を移してから CI を動かす。
