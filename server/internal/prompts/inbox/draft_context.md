{{with .Background}}{{if eq $.Language "日本語"}}

<persona-context kind="context" title="返信下書き用の内部背景（非公開メモ。事実確認と口調合わせにのみ使用し、そのまま引用や漏洩をしない）">
{{- if or (eq $.Item.ContentCoverage "partial") (eq $.Item.ContentCoverage "opaque")}}
## 未検証の背景（現在のメッセージの事実ではない）
現在のメッセージの可視内容は不完全（{{ctx $.Item.ContentCoverage}}）です。以下の知識ベース・タスク・過去履歴は未検証の背景にすぎず、過去のチケット番号・インシデント番号・サービス名・リンク・重大度を今回の出来事の事実として返信に含めないでください。
{{- end}}
{{- if or .Now .ReplyTarget .ReplyTo}}
## 返信対象
{{- with .Now}}
- 最新メッセージ時刻：{{ctx .}}
{{- end}}{{- with .ReplyTarget}}
- 直接返信する相手と内容：{{ctx .}}
{{- end}}{{- with .ReplyTo}}
- 送信先：{{ctx .}}
{{- end}}
{{- end}}
{{- with .PersonInfo}}
## 相手の情報{{with $.Background.PersonName}} · {{ctx .}}{{end}}
{{ctx .}}
{{- end}}
{{- with .ChatSummary}}
## この会話の背景{{with $.Background.ChatName}} · {{ctx .}}{{end}}
{{ctx .}}
{{- end}}
{{- with .Projects}}
## 関連プロジェクトの最新状況
{{- range .}}
### {{ctx .Name}}
{{- with .Summary}}
{{ctx .}}
{{- end}}{{- with .Recent}}
直近の記録：
{{- range .}}
{{ctx .}}
{{- end}}{{- end}}
{{- end}}
{{- end}}
{{- with .Tasks}}
## 進行中・直近のタスク
{{- range .}}
- {{ctx .Title}}（{{ctx .State}}）{{with .Detail}}：{{ctx .}}{{end}}
{{- end}}
{{- end}}
{{- with .ExtraHistory}}
## この会話の以前のやり取り（ナレッジベースより）
{{ctx .}}
{{- end}}
{{- with .OwnerStyle}}
## この会話でのユーザー自身の過去の発言例（口調・長さ・呼び方の参考のみ。内容をそのまま再利用しない）
{{- range .}}
- {{ctx .}}
{{- end}}
{{- end}}
</persona-context>{{else if $.Language}}

<persona-context kind="context" title="Internal background for drafting (private reference only; use for facts, role boundaries and tone; never leak or quote private notes)">
{{- if or (eq $.Item.ContentCoverage "partial") (eq $.Item.ContentCoverage "opaque")}}
## Unverified background (NOT facts about this message)
The current message's visible content is incomplete ({{ctx $.Item.ContentCoverage}}). Everything below from the knowledge base, tasks, or earlier history is unverified background only — never bind historical ticket/incident/order IDs, service names, URLs, or severities as facts about this message.
{{- end}}
{{- if or .Now .ReplyTarget .ReplyTo}}
## Reply target
{{- with .Now}}
- Latest message time: {{ctx .}}
{{- end}}{{- with .ReplyTarget}}
- Directly replying to: {{ctx .}}
{{- end}}{{- with .ReplyTo}}
- Destination: {{ctx .}}
{{- end}}
{{- end}}
{{- with .PersonInfo}}
## About the sender{{with $.Background.PersonName}} · {{ctx .}}{{end}}
{{ctx .}}
{{- end}}
{{- with .ChatSummary}}
## Conversation profile{{with $.Background.ChatName}} · {{ctx .}}{{end}}
{{ctx .}}
{{- end}}
{{- with .Projects}}
## Relevant projects
{{- range .}}
### {{ctx .Name}}
{{- with .Summary}}
{{ctx .}}
{{- end}}{{- with .Recent}}
Recent timeline:
{{- range .}}
{{ctx .}}
{{- end}}{{- end}}
{{- end}}
{{- end}}
{{- with .Tasks}}
## Active & recent tasks
{{- range .}}
- {{ctx .Title}} ({{ctx .State}}){{with .Detail}}: {{ctx .}}{{end}}
{{- end}}
{{- end}}
{{- with .ExtraHistory}}
## Earlier messages in this same conversation (from knowledge base)
{{ctx .}}
{{- end}}
{{- with .OwnerStyle}}
## User's own recent replies in this chat (for tone, brevity and form of address only; do not reuse old answers)
{{- range .}}
- {{ctx .}}
{{- end}}
{{- end}}
</persona-context>{{else}}

<persona-context kind="context" title="起草回复的内部背景（仅供核对事实、分工和口吻，严禁外泄不适合对方知道的私密信息）">
{{- if or (eq $.Item.ContentCoverage "partial") (eq $.Item.ContentCoverage "opaque")}}
## 未核实背景（不是当前消息的事实）
当前消息的可见正文不完整（{{ctx $.Item.ContentCoverage}}）。以下来自知识库、任务或更早会话的历史记录仅为未核实背景，绝不可把其中的历史工单号、事件编号、服务名、链接或告警级别当作本条消息的事实。
{{- end}}
{{- if or .Now .ReplyTarget .ReplyTo}}
## 当前回复目标
{{- with .Now}}
- 最新消息时间：{{ctx .}}
{{- end}}{{- with .ReplyTarget}}
- 要直接回应：{{ctx .}}
{{- end}}{{- with .ReplyTo}}
- 发送位置：{{ctx .}}
{{- end}}
{{- end}}
{{- with .PersonInfo}}
## 对方信息{{with $.Background.PersonName}} · {{ctx .}}{{end}}
{{ctx .}}
{{- end}}
{{- with .ChatSummary}}
## 会话档案{{with $.Background.ChatName}} · {{ctx .}}{{end}}
{{ctx .}}
{{- end}}
{{- with .Projects}}
## 相关项目进展
{{- range .}}
### {{ctx .Name}}
{{- with .Summary}}
{{ctx .}}
{{- end}}{{- with .Recent}}
近期动态：
{{- range .}}
{{ctx .}}
{{- end}}{{- end}}
{{- end}}
{{- end}}
{{- with .Tasks}}
## 进行中与近期任务
{{- range .}}
- {{ctx .Title}}（{{ctx .State}}）{{with .Detail}}：{{ctx .}}{{end}}
{{- end}}
{{- end}}
{{- with .ExtraHistory}}
## 本会话更早的相关记录（知识库）
{{ctx .}}
{{- end}}
{{- with .OwnerStyle}}
## 用户在本会话的历史回复样本（仅参考口吻、长短和称呼，不要复用旧内容）
{{- range .}}
- {{ctx .}}
{{- end}}
{{- end}}
</persona-context>{{end}}{{end}}
