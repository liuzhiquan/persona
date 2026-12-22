Approve the plan and resume, clearing a stop. Only after kb_history_plan and the user asked; after a stop, check kb_history_status. `slow:true` means the slowest pace for two hours; `slow:false` clears slow-response backoff; omitted preserves it. `requeue_deferred` retries deferred chats after a read-mode change or request.{{template "shared/mcp_language" .}}

```json
{
  "type": "object",
  "required": ["source"],
  "properties": {
    "source": {
      "type": "string",
      "description": "connector id"
    },
    "slow": {
      "type": "boolean",
      "description": "slowest pace for two hours"
    },
    "requeue_deferred": {
      "type": "boolean",
      "description": "retry deferred chats from saved positions"
    }
  }
}
```
