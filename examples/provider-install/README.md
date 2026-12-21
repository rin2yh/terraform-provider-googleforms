# provider のローカルインストール

コマンドはすべてリポジトリ直下で実行する。

1. Terraform を入れる。版は [mise.toml](../../mise.toml) で固定している。

   ```sh
   mise install
   ```

2. provider をビルドしてインストールする。

   ```sh
   mise run install   # go install と同じ。バイナリは $(go env GOBIN) か $(go env GOPATH)/bin に入る
   ```

3. [.terraformrc](./.terraformrc) はひな形なので、リポジトリ内のファイルは書き換えない。リポジトリの外へコピーし、`dev_overrides` のパスを手順 2 の出力先に置き換えて、`TF_CLI_CONFIG_FILE` で指す。

   ```sh
   mkdir -p ~/.config/googleforms
   sed "s|/Users/<you>/go/bin|$(go env GOPATH)/bin|" \
     examples/provider-install/.terraformrc > ~/.config/googleforms/terraformrc
   export TF_CLI_CONFIG_FILE=~/.config/googleforms/terraformrc
   ```

   `GOBIN` を設定しているなら `$(go env GOPATH)/bin` を `$(go env GOBIN)` に替える。
   `~/.terraformrc` に置いてもよいが、ほかの Terraform の作業にも効いてしまう。

4. 認証を済ませる。個人アカウントなら、自前の OAuth クライアント（デスクトップ アプリ）で ADC を作る。gcloud 既定のクライアントでは Forms と Drive のスコープが拒否される。クライアントの作り方は [README の「個人アカウント」](../../README.md#個人アカウントmy-drive-で動作確認) を見る。ADC が無いと plan は provider の設定の段階で失敗する。

   ```sh
   gcloud auth application-default login \
     --client-id-file="$HOME/.config/googleforms/client_secret.json" \
     --scopes=https://www.googleapis.com/auth/forms.body,https://www.googleapis.com/auth/drive.file,https://www.googleapis.com/auth/cloud-platform
   ```

5. `terraform init` は実行しない。`examples/` を対象に `terraform plan` から始める。
   `dev_overrides` が効いていれば、plan の冒頭に「Provider development overrides are in effect」と警告が出る。

   ```sh
   mise exec -- terraform -chdir=examples plan
   ```
