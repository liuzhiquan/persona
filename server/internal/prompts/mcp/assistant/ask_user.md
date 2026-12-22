{{if .Sota}}Multiple-choice only. internal=execution; owner needs why_owner/owner_action (+prior_decision/new_context/recommend for decisions). No secrets/inferred consent. Await receipt; end turn if wait=false. Never default external/spending/personal/irreversible actions. Acceptance/visual: task_review(needs_user)+visual_evidence+todo_id.{{else}}Multiple-choice questions. internal=supervisor execution choices; unanswered grants no authority. Owner needs why_owner/owner_action (personal_unlock is in-app); non-action decisions also need prior_decision, new_context, recommend. No credentials. wait=true (default) holds (new input withdraws; queued input may release after 2m); wait=false returns now. Never default outward/spending/personal/irreversible actions. Task acceptance/visual checks: task_review(needs_user)+visual_evidence (output checks refused).{{template "shared/mcp_language" .}}{{end}}

```json
{
  "type": "object",
  "required": ["questions"],
  "properties": {
    "todo_id": {
      "type": "string"
    },
    "decision_scope": {
      "type": "string",
      "enum": ["internal", "owner"]
    },
    "why_owner": {
      "type": "string",
      "enum": ["priority", "acceptance", "only_owner_knows", "visible_to_others", "irreversible"]{{if not .Sota}},
      "description": "Owner reason"{{end}}
    },
    "owner_action": {
      "type": "string",
      "enum": ["personal_unlock", "login", "second_factor", "experience_check", "spending"]{{if not .Sota}},
      "description": "Owner action; no credentials"{{end}}
    },
    "prior_decision": {
      "type": "string"{{if not .Sota}},
      "description": "Prior stance/date or none"{{end}}
    },
    "new_context": {
      "type": "string"{{if not .Sota}},
      "description": "Change or gap since prior decision"{{end}}
    },
    "wait": {
      "type": "boolean"{{if not .Sota}},
      "description": "false: return now"{{end}}
    },
    "deadline": {
      "type": "string"{{if not .Sota}},
      "description": "1m–30d duration/RFC3339; needs reversible+recommend"{{end}}
    },
    "reversible": {
      "type": "boolean",
      "description": "{{if .Sota}}true for defaults; false for external/delete/spend/prod{{else}}true allows default; false for delete/external/spend/prod{{end}}"
    },
    "context_view": {
      "type": "object"{{if not .Sota}},
      "description": "Read-only view ≤32 KiB + text fallback; no HTML/inputs"{{end}},
      "required": ["fallback"],
      "properties": {"fallback": {"type": "string", "minLength": 1, "maxLength": 2000}}
    },
    "questions": {
      "type": "array",
      "minItems": 1,
      "maxItems": 4,
      "items": {
        "type": "object",
        "required": ["question", "options"],
        "properties": {
          "question": {
            "type": "string",
            "description": "{{if eq .Lang "ja"}}1〜2文の見出し（回答キー）{{else if eq .Lang "en"}}1–2 sentence headline (answer key){{else}}1–2句标题（答案键）{{end}}"
          },
          "body": {
            "type": "string",
            "maxLength": 16384,
            "description": "{{if eq .Lang "ja"}}複数行の下書き・理由（UTF-8≤16KiB、NUL不可）{{else if eq .Lang "en"}}Multiline draft/rationale (≤16 KiB UTF-8, no NUL){{else}}多行草稿/理由（UTF-8≤16KiB，禁NUL）{{end}}"
          },
          "body_format": {
            "type": "string",
            "description": "{{if eq .Lang "ja"}}markdown 装飾、他は純テキスト{{else if eq .Lang "en"}}markdown formats; else plain text{{else}}markdown 排版，其余纯文本{{end}}"
          },
          "header": {
            "type": "string",
            "description": "≤12 chars"
          },
          "multiSelect": {
            "type": "boolean"
          },
          "recommend": {
            "type": "string",
            "description": "Option label"
          },
          "options": {
            "type": "array",
            "minItems": 2,
            "maxItems": 4,
            "items": {
              "type": "object",
              "required": ["label"],
              "properties": {
                "label": {
                  "type": "string"
                },
                "description": {
                  "type": "string"
                },
                "grants_execute": {
                  "type": "boolean",
                  "description": "{{if .Sota}}true only on explicit owner choice to continue a read-only task writably; never spending/outward/irreversible{{else}}true only on explicit owner choice for read-only task writable continuation (records strict continuation-gate execute grant; spending/personal unlock/outward/irreversible still need Start/approval){{end}}"
                }
              }
            }
          }
        }
      }
    }
  }
}
```
