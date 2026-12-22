{{if .Sota}}List chats (newest first, current marked).{{else}}List chats, newest first with IDs, status and previews. Current chat marked.{{template "shared/mcp_language" .}}{{end}}

```json
{
  "type": "object",
  "properties": {
    "query": {
      "type": "string"{{if not .Sota}},
      "description": "case-insensitive match on title or last message"{{end}}
    },
    "tag": {
      "type": "string"{{if not .Sota}},
      "description": "exact tag"{{end}}
    },
    "include_archived": {
      "type": "boolean"{{if not .Sota}},
      "description": "include marked archives"{{end}}
    },
    "former_main": {
      "type": "boolean"{{if not .Sota}},
      "description": "Main chat only: main chats replaced by Clear context or New main chat, newest first (max 10). IDs and times only; conversation_read if needed."{{end}}
    },
    "limit": {
      "type": "integer"{{if not .Sota}},
      "description": "default 30, max 100"{{end}}
    },
    "scope": {
      "type": "string",
      "enum": [
        "own",
        "space",
        "main",
        "all"
      ]
    },
    "space": {
      "type": "string",
      "description": "{{if .Sota}}slug for scope=space{{else}}slug for scope=space (default scope: own){{end}}"
    }
  }
}
```
