# provider のローカルインストール

1. provider をビルドしてインストールする。

   ```sh
   make install   # go install と同じ。バイナリは $(go env GOBIN) か $(go env GOPATH)/bin に入る
   ```

2. [.terraformrc](./.terraformrc) を `~/.terraformrc` にコピーし、`dev_overrides` のパスを手順 1 の出力先に書き換える。
   ホームの設定を変えたくなければ、環境変数で指してもよい。

   ```sh
   export TF_CLI_CONFIG_FILE="$PWD/examples/provider-install/.terraformrc"
   ```

3. `terraform init` は実行しない。`examples/` で `terraform plan` から始める。
   `dev_overrides` が効いていれば、plan の冒頭に「Provider development overrides are in effect」と警告が出る。

   ```sh
   cd examples
   terraform plan
   ```
