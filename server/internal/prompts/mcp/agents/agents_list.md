{{if .Sota}}List Agents, session IDs, pending cards; let ultracode work.{{else}}List coding Agents by state. Rows show machine, session_id, project, title, latest update/message, launcher, usage_limit (resets_at if known; use agent_switch) and ultracode (on = multi-agent, wait without nudging; absent = unknown). Done and muted include conclusions when known. Page with offset/limit; output keeps head, tail and launcher health (default 9000 bytes).

Answer questions by interaction_id with interaction_answer; approve in the app.{{template "shared/mcp_language" .}}{{end}}

```json
{
  "type": "object",
  "properties": {
    "state": {
      "type": "string",
      "enum": ["active", "needs_you", "user_needs_you", "working", "unread", "idle", "done", "muted", "archived", "all"],
      "description": "{{if .Sota}}active=needs_you+working+unread (default); user_needs_you=badge; done=24h.{{else}}needs_you: all waits including supervisor-held. user_needs_you: badge sessions, including terminal waits; folds children, excludes held-only, quiet and muted. Default active: needs_you+working+unread (finished unseen). done: last 24h. all includes archived.{{end}}"
    },
    "machine": {
      "type": "string"
    },
    "query": {
      "type": "string"{{if not .Sota}},
      "description": "filter by title / project / directory"{{end}}
    },
    "limit": {
      "type": "integer"
    },
    "offset": {
      "type": "integer"
    },
    "max_bytes": {
      "type": "integer",
      "default": 9000
    }
  }
}
```
