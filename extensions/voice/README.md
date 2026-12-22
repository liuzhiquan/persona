# Realtime voice (实时语音)

[简体中文](README.zh-CN.md) · [Extension development](../../docs/development.md) · [Installation](../../docs/installation.md)

Full-duplex voice conversations with Persona in the apps, with an optional live talking-head avatar, and meeting transcription on the hub, over **your own GPT-Live-compatible realtime service** or an OpenAI-compatible STT + Chat LLM + TTS pipeline. This is the official package of the hub's former built-in `voice` extension (`personad voice`, the hub's `server/internal/modules/voice`): the same id, contributions, secrets and settings, as a program built with the official Go SDK. Version 1.3.0 converges the standalone package with the built-in voice module recorded as 1.2.25 at `port.json`'s `source`.

It needs a hub at build `202612191956` or later (`engines.persona`): such a hub opens the extension event socket (`GET /api/v1/ws`) and the live-call report routes to the scoped extension token, knows `style.read` (since `202612101205`) and `todos.read`, and gives the package its scoped hub access.

| Extension point | Contribution | Behavior |
| --- | --- | --- |
| `voice` | `voice` | The apps' calls: `GET /ws` (the call wire, protocol 1 and 2), `GET /info` (its features: target, runs, asks, resume, suspend, speak, meeting, meeting_duplex, hold, dictation, reply, call, playout), `GET /models`, `GET /voices`, `POST /speak`, and `GET /avatar/ws` (a call's avatar video, when the call negotiated one). |
| `transcription` | `gpt-live` | Meeting transcription jobs on the hub (`GET /transcription/gpt-live/ws`, `…/info`), live and replay. |

A call's runs follow the owner's conversations over the hub's `/api/v1/ws` event socket (the same socket link as the built-in: `agent.changed` plus session, item, card and `live_calls` updates). The apps pick the running `voice` extension by kind, so no client changes.

## Setup

1. Have a GPT-Live-compatible realtime endpoint (`wss://<host>/v1/live`; the `codex` and OpenAI `realtime` dialects work too), a `pipeline` endpoint (`http(s)://<host>/v1` with OpenAI-compatible STT, Chat Completions and streaming TTS), or DeepSeek's speech API through the `pipeline` dialect (`stt_format`/`tts_format` `deepseek`).
2. Install the extension, set **服务地址** (the address) and paste the key into **API Key**. The key is a required secret: until it is saved the hub shows the extension as needing setup and does not start it. Keyless loopback/private endpoints and `pipeline` work without a key.
3. For a pipeline call, set `stt_url` (and optionally `stt_model`, `stt_format`, `stt_key`) and a streaming TTS endpoint (`tts_url`, OpenAI-compatible `…/v1/audio/speech`; optionally `tts_model`, `tts_format`, `tts_default_voice`, `tts_sample_rate`, `tts_send_language`, `tts_key`).
4. Optionally the live avatar (docs/assistant/voice.md, "Avatar"): the avatar service's start endpoint (`avatar_url`, a LiveKit avatar participant service; `avatar_dialect` `generic`), its optional key (`avatar_key`), the LiveKit server (`avatar_room_url`, `ws://` or `wss://`) with its API key and secret (`avatar_room_api_key`, `avatar_room_api_secret`), and optionally `avatar_id`, `avatar_video` (`720@25` by default, or `448x768@25`), `avatar_listen` and `avatar_listen_models`. The avatar is on when `avatar_url`, `avatar_room_url` and both LiveKit secrets are set; listening reactions additionally need `avatar_listen` and a listed model. The extension joins the room over WebRTC, so it cannot run in the sandbox for the avatar, and a remote avatar service must reach the LiveKit server too.
5. Optionally call archives: `archive_machine` (a computer id) and `archive_dir` (`~/…` or absolute, default `~/PersonaCalls`) keep the built-in's Markdown call archive settings (see "Differences" for the host route still needed to write files there).

Each key goes only to its own address: `key` to `url`, `stt_key` to `stt_url`, `tts_key` to `tts_url`, `avatar_key` to `avatar_url`. The LiveKit API key and secret never leave the machine: they sign each call's room tokens there.

## Permissions

No full hub token (`hub_api`). The program asks for these named scopes and nothing more:

| Scope | What for |
| --- | --- |
| `kb.read` | `search_knowledge`, `voice_kb_get`, topics (`GET /api/v1/kb-search`, `/api/v1/kb/…`) |
| `agents.read` | the bound conversation, its transcript, cards and triage switches; the `/api/v1/ws` event socket |
| `agents.control` | sending a delegated task, answering a card, Stop, and reporting/ending this extension's live calls |
| `machines.read` | the computer's name and whether it is online |
| `assistant.ask` | the main conversation (where it runs, starting one) |
| `style.read` | the tone card a call speaks with and the assistant's name (`GET /api/v1/style/resolve`, read only) |
| `todos.read` | open to-dos in a bound call's snapshot (`GET /api/v1/tasks`, `/api/v1/modules/personal-todos/items`, `/api/v1/todos` fallback) |

Outbound network: the manifest lists only the addresses you write in `url`, `stt_url`, `tts_url`, `avatar_url` and `avatar_room_url` (`config:<field>:http`: `ws://` and `http://` allowed for a service on your own network). These entries are enforced only when the extension runs sandboxed, where the hub's egress proxy is its only way out; with the sandbox off (as the avatar needs) nothing holds it to them. The avatar's media goes over WebRTC to the LiveKit server, which the sandbox's egress proxy does not carry.

Version 1.3.0 asks for one more hub scope (`todos.read`), one more network setting (`stt_url`) and one more optional secret (`stt_key`) than 1.1.7, so an upgrade from 1.1.7 asks the owner's consent. Older releases: 1.1.7 asked for what 1.1.1 asked for; 1.1.1 asked for more than 1.0.1 (`style.read` and the two avatar addresses); since 1.1.1 there are also three optional avatar secrets (`avatar_key`, `avatar_room_api_key`, `avatar_room_api_secret`).

## Differences from the built-in and host seams

The package runs on an extension's scoped token, so it sees what every extension sees. Most built-in features are now ported (pipeline/DeepSeek speech formats, per-provider streaming TTS, chat headers/extra body, Volcengine wire fixes, continuous meeting calls, hybrid listening, avatar controls/expressions, playout, live-call registry and origin device, snapshot refresh, quick read tools and outbound-call logic). The remaining differences, and the small host seams needed to close the ones marked **seam**, are:

1. Conversations in a space (such as the health space) cannot be called, and private cards are neither announced nor answered by voice.
2. What a call says to the main conversation no longer counts as your own input for recovering a reply that went missing (hub extension-token semantics). Live user-spoken delegations carry `X-Persona-Voice-Origin-Device` from the verified paired device of a live call.
3. When a turn arrives from elsewhere, only the built-in Lark bot is named; any other channel is "another channel" (the hub's channel list is not open to extensions).
4. **Call archive (host seam).** The built-in's archive engine is ported: finished lines are kept in call memory, written as one Markdown file with header, timestamps and roles when the call ends, through `POST /api/v1/machines/{mid}/files/mkdir` and `…/files/write` with the built-in's retry/backoff, pending cap and shutdown flush; `archive_machine` and `archive_dir` stay in the form and are normalized as before. The current hub closes every route under `/api/v1/machines/{mid}/files*` to extension tokens (`voice_routes_scope_test.go`, closed family), so a real hub refuses the write with `403 permission_denied` and the archive is logged as not written and dropped (the built-in's 4xx handling). **Seam**: the host needs a narrow archive write capability for the voice extension (for example a dedicated create-only route/scope bounded to `archive_dir` with the node write guard, or the built-in's `/files/mkdir` + `/files/write` opened only to an archive scope), and the built-in-to-package handoff guard `voiceArchiveSet` lifted once it ships; no Core change is made here.
5. **Upstream sources (host seam).** The settings form is the only user-configured source; `key_file`, `key_command`, `ssh` and the `fake` dialect remain built-in-only. The code consumes `PERSONA_VOICE_HUB_CONFIG`, `PERSONA_VOICE_GATEWAY_CONFIG`, `PERSONA_VOICE_VOLC_CONFIG` and `PERSONA_VOICE_DEEPSEEK_CONFIG` through the same `Merge` as the built-in when the host supplies them as process environment, so a quota gateway's, Volcengine Speech's, hub.json's or auto-DeepSeek upstream builds identically. **Seam**: the hub's `voiceSpec` currently appends those env vars only for the built-in/stand-in; forwarding them to the official package (`version >= 1.3.0`) enables the automatic upstreams with no package change. DeepSeek's pipeline upstream can already be configured directly through the form (`dialect: pipeline`, DeepSeek STT/TTS URLs, `stt_format`/`tts_format: deepseek`).
6. A meeting call checks its room by the target's session row (`origin` `meeting`, `origin_ref` the recording); a room whose meeting ended (`409 meeting_ended`) ends the call as "not a meeting's room".
7. **Shared meeting materials only from the meeting bot.** A continuous meeting call knows documents, links and images shared in the meeting only from `meeting_context` frames the meeting bot sends on the call. `GET /api/v1/recordings/{id}/artifacts` stays closed to extension tokens; the package's `meetingArtifacts` returns none. **Seam**: open a bounded read route/scope for the recording's shared artifacts to the voice extension if bot-less parity is wanted.
8. **Outbound call mode and follow-ups (host seam).** `mode: "call"` and its context packet logic are ported, but `GET /api/v1/assistant/calls/{id}` stays full-credentials-only, so an outbound call through the package ends as `call_unverified`; `GET /api/v1/assistant/followups` is likewise closed, so the `schedule_list` tool reports a failed read instead of listing scheduled follow-ups. Neither blocks ordinary calls; both need narrow read routes/scopes for parity.
9. The owner's language is the one the hub gave at start (`initialize`'s locale, kept over the event socket's hello); the settings form is Chinese (the manifest's own text, shown for Simplified Chinese), with every setting and secret also in English and Japanese (`l10n/`), in the built-in's words.
10. Missing key: the package shows "needs setup" and does not start; the built-in ran and said so in `/info`.
11. Calls going on now, avatar listening/controls, snapshot refresh, quick read tools (`voice_kb_get`, `voice_todo_list`, `voice_schedule_list`, status/stop/answer-card controls), playout reports and transcription caption-tail fixes match the built-in; the hub build floor keeps the socket and live-call routes available.

## How the port is kept honest

The program is the built-in's code. `tools/portcheck/check.sh` checks it against the persona revision in `port.json`: 133 files are the hub's as they are (imports rewritten), 463 declarations in 49 files of minimal copies of the hub's private packages (`internal/{channel,transcript,compat,nodeproto,prompts,i18n,lazyre,assistantwire,wireids}`) are its declarations byte for byte, `internal/hubapi` is the hub's `proto` types cut down to the fields read (checked to be exactly that and decoding the hub's own fixtures), the 508 templates and catalogs are copied byte for byte, and every other file is listed with what changed and why (including 11 built-in-only source files dropped: fake dialect, ssh/key_command, module shell and official-package record). `persona-extension.json`'s version must be at or above the `official_package.json` record at the source (1.3.0 >= 1.2.25): a standalone release may lift the version for package-only fixes, never below the recorded port. `tools/portcheck/extract.sh` regenerates the copies; `tools/portcheck/hub-fixtures.sh` regenerates `testdata/hub`, the hub's own encoding of the types read, which `TestHubTypesDecodeHubFixtures` decodes.

## Development

```sh
go -C extensions/voice test -race ./...
extensions/voice/tools/portcheck/check.sh   # fetches persona at port.json's revision, or pass a checkout
scripts/extensions/package.sh voice
```
