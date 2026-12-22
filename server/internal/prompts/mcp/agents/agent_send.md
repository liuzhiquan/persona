{{if .Sota}}Send to an Agent (`effort` sets running effort; `resume`+`resume_why` resumes); `agent_send_advanced` for tasks/handoffs/waits.

```json
{
  "type": "object",
  "required": ["machine", "session_id", "text"],
  "properties": {
    "machine": {"type": "string"},
    "session_id": {"type": "string"},
    "text": {"type": "string"},
    "effort": {"type": "string", "enum": ["auto", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"]},
    "resume": {"type": "boolean"},
    "resume_why": {"type": "string"},
    "attachments": {"type": "array", "maxItems": 8, "items": {"type": "string"}, "description": "Absolute paths of conversation attachments."}
  },
  "additionalProperties": false
}
```{{else}}Busy Agents may queue sends. /exit or /quit stops but keeps the tab. Reuse this Agent for same-feature follow-ups.

dialog_open: retry with dismiss_notice only if Enter alone closes it. For permissions/pickers notify user or use interaction_answer.

For handoff, receiver confirms head or artifact_ref. Node ack starts result wait.

`wait_seconds`: observe ≤50s inline after dispatch. Input/session IDs plus completed (this input's reply), question (pending interaction_id), timeout/cancelled/unavailable/interrupted/failed. Never answers, accepts tasks, resends or cancels. task_review still supervises. Older nodes time out safely.

Ordinary non-handoff `reply_wake`: immediate (default), deferred or none (no reply-only wake, read via agent_read). Completion, review, failure, blocked, question and decision signals unchanged.{{template "shared/mcp_language" .}}

```json
{
  "type": "object",
  "required": ["machine", "session_id", "text"],
  "properties": {
    "communication_scope": {"type":"object","description":"Main-only approval request; no dispatch"},
    "communication_authorization_id": {"type":"string"},
    "wait_seconds": {
      "type": "integer",
      "minimum": 0,
      "description": "0/omitted: normal receipt"
    },
    "reply_wake": {"type":"object","required":["mode"],"additionalProperties":false,"properties":{"mode":{"type":"string","enum":["immediate","deferred","none"]},"interval_seconds":{"type":"integer","minimum":1,"maximum":21600,"description":"deferred: default 600. immediate/none: reject before send"}}},
    "machine": {
      "type": "string"
    },
    "session_id": {
      "type": "string"
    },
    "text": {
      "type": "string"
    },
    "effort": {
      "type": "string",
      "enum": ["auto", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"],
      "description": "Set running Agent effort before send (persists)"
    },
    "inbox_item": {
      "type": "string",
      "description": "Link task to Inbox ID"
    },
    "resume": {
      "type": "boolean",
      "description": "Resume in context with text first. Requires resume_why. Only owner can resume owner/exit stops"
    },
    "resume_why": {
      "type": "string",
      "description": "User-visible reason"
    },
    "todo_id": {
      "type": "string",
      "description": "Resume own open/done to-do (done needs owner confirmation) or omit to adopt"
    },
    "dismiss_notice": {
      "type": "boolean",
      "description": "Press Enter first. Other dialogs refused"
    },
    "attachments": {
      "type": "array",
      "maxItems": 8,
      "items": { "type": "string" },
      "description": "Only absolute paths to this chat's files/images. Copied and appended"
    },
    "handoff": {
      "type": "object",
      "required": ["todo_id", "receiving_todo_id", "check", "until"],
      "additionalProperties": false,
      "properties": {
        "todo_id": { "type": "string" },
        "receiving_todo_id": { "type": "string" },
        "head": { "type": "string", "description": "Full candidate commit ID" },
        "artifact_ref": { "type": "string", "description": "Non-code: verified artifact URL/path instead of head" },
        "stage": { "type": "string", "description": "e.g. research, review" },
        "summary": { "type": "string", "description": "Gate scope" },
        "deliverables": { "type": "array", "maxItems": 8, "items": { "type": "string" } },
        "open_risks": { "type": "array", "maxItems": 8, "items": { "type": "string" } },
        "check": { "type": "string" },
        "until": { "type": "string", "description": "Duration or RFC 3339 deadline" }
      }
    },
    "task": {
      "type": ["object", "null"],
      "description": "Main/lead: supervise new work first with done_when. Repeat on open task: keep title, update criteria. Failed sends create none. Replies: omit/null. part_of/after: task_plan",
      "additionalProperties": false,
      "properties": {
        "title": {
          "type": "string",
          "description": "{{if eq .Lang "en"}}the task in a short line (English, under 20 characters){{else if eq .Lang "ja"}}短いタスク名（日本語、20文字未満）{{else}}the task in a short line (Chinese, under 20 characters){{end}}"
        },
        "done_when": {
          "type": "array",
          "maxItems": 6,
          "items": { "type": "string" },
          "description": "Verifiable results"
        },
        "expect_minutes": {
          "type": "integer",
          "description": "Minutes without progress until considered stuck"
        }
      }
    }
  }
}
```{{end}}
