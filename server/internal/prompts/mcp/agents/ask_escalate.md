{{if .Sota}}Escalate card to owner (secrets/spend/delete/outward/irreversible/goal). Pass todo_id or interaction_id.{{else}}Hand routed cards to the owner only for owner-only decisions (secrets, spending, deletion, outward messages, irreversible or goal changes); otherwise use interaction_answer. Exactly one of todo_id or interaction_id. Ordinary owner decisions need recommend, prior_decision and new_context; personal action, secret and form cards are exempt. Do not ask twice.{{template "shared/mcp_language" .}}{{end}}

```json
{
  "type": "object",
  "required": ["reason"],
  "properties": {
    "links": {
      "type": "array",
      "maxItems": 4,
      "items": {
        "type": "object",
        "required": [
          "label",
          "url"
        ],
        "properties": {
          "label": {
            "type": "string"
          },
          "url": {
            "type": "string"
          }
        }
      }
    },
    "link": {"type": "string"},
    "todo_id": {
      "type": "string"
    },
    "interaction_id": {
      "type": "string"
    },
    "reason": {
      "type": "string"{{if not .Sota}},
      "description": "what the user must decide and why, in their language"{{end}}
    },
    "recommend": {
      "type": "string"{{if not .Sota}},
      "description": "recommended choice"{{end}}
    },
    "prior_decision": {
      "type": "string"{{if not .Sota}},
      "description": "earlier owner position and date, or \"none\""{{end}}
    },
    "new_context": {
      "type": "string"{{if not .Sota}},
      "description": "what changed or why the prior decision does not cover this"{{end}}
    },
    "why_owner": {
      "type": "string",
      "enum": ["irreversible", "visible_to_others", "priority", "acceptance", "only_owner_knows"]{{if not .Sota}},
      "description": "with push grading, irreversible, visible_to_others and only_owner_knows push; others wait in Needs you"{{end}}
    },
    "p0": {
      "type": "boolean"{{if not .Sota}},
      "description": "true if the user must act now; pushes even with push grading"{{end}}
    }
  }
}
```
