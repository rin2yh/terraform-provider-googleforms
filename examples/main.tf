terraform {
  required_providers {
    googleforms = {
      source = "local/googleforms"
    }
  }
}

provider "googleforms" {
  # 省略すると環境変数 GOOGLEFORMS_CREDENTIALS（同じくパスか JSON 本文）を読み、
  # それも空なら Application Default Credentials（ADC）を使う。
  # credentials = "/path/to/service-account.json" # 資格情報 JSON（SA 鍵など）のパスか JSON 本文

  # Workspace でドメイン全体の委任を使うとき、なりすます利用者。SA 鍵が要る。
  # impersonate_user = "forms-bot@example.com"

  # 既定は drive.file だけ（このプロバイダが同じ OAuth クライアント・資格情報で作ったファイルだけに触れる）。
  # 既存のフォームを import するとき、手で作った既存フォルダへ folder_id で置くとき、
  # 共有ドライブで運用するとき、作成時と別の資格情報で扱うときは drive にする。
  # drive は制限付きスコープ。
  # scopes = [
  #   "https://www.googleapis.com/auth/drive",
  # ]
}

resource "googleforms_form" "survey" {
  title          = "GopherCon 参加者アンケート"
  document_title = "gophercon-survey" # Drive 上のファイル名。変えると Drive で改名する（回答は残る）
  description    = "当日の感想を教えてください。"

  email_collection_type = "VERIFIED" # DO_NOT_COLLECT | VERIFIED | RESPONDER_INPUT
  published             = true
  accepting_responses   = true

  # 移動先のフォルダ。My Drive 直下に置くなら書かない（"root" は指定できない）。
  # folder_id = "0AbCdEfGhIjKlUk9PVA"

  items = [
    {
      key      = "name"
      type     = "short_answer"
      title    = "お名前"
      required = true
    },
    {
      key   = "session"
      type  = "radio"
      title = "いちばん良かったセッション枠"
      options = [
        "午前",
        "午後",
        "LT",
      ]
      required = true
    },
    {
      key   = "topics"
      type  = "checkbox"
      title = "興味のある分野"
      options = [
        "Web",
        "CLI",
        "インフラ",
        "ツール開発",
      ]
    },
    {
      key   = "experience"
      type  = "dropdown"
      title = "Go の経験年数"
      options = [
        "1 年未満",
        "1〜3 年",
        "3 年以上",
      ]
    },
    {
      key         = "feedback_section"
      type        = "section"
      title       = "フィードバック"
      description = "自由にお書きください。"
    },
    {
      key   = "comment"
      type  = "paragraph"
      title = "ご意見・ご感想"
    },
  ]
}

output "responder_uri" {
  description = "回答用の URL"
  value       = googleforms_form.survey.responder_uri
}

output "edit_uri" {
  description = "編集用の URL"
  value       = googleforms_form.survey.edit_uri
}
