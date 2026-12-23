{{if .Sota}}Notify user. Only owner decisions, subscribed tasks, and one-time `owner_quote` requests ring phone; unverified P0 is held. A held notice has not alerted the user.{{else}}Send a push notification (tap opens this chat). Only owner decisions, owner-subscribed scheduled/watch tasks, and verified one-time `owner_quote` requests ring the phone; others stay in App notifications. Push grading/attention modes hold unverified P0 and unsubscribed notices without re-pushing or briefing entry; when held, the user was not alerted.{{template "shared/mcp_language" .}}{{end}}

```json
{
  "type": "object",
  "required": ["title", "body"],
  "properties": {
    "title": {
      "type": "string"
    },
    "body": {
      "type": "string"
    },
    "push_level": {
      "type": "string",
      "enum": ["P0", "P1"]{{if not .Sota}},
      "description": "Omit for default (rings if subscribed/quoted; else held). P1: hold under grading. P0 without verified subscription or owner_quote is held like P1."{{end}}
    },
    "owner_quote": {
      "type": "string"{{if not .Sota}},
      "description": "Optional: exact quote of the owner's request in this chat (e.g. 'tell me when X is ready'); verified once by the server."{{end}}
    },
    "related_key": {
      "type": "string"{{if not .Sota}},
      "description": "Optional subject key (PR URL or to-do id) for 12h dedup and grouping under push grading."{{end}}
    }
  }
}
```
