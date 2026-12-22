# 实时语音

[English](README.md) · [扩展开发](../../docs/development.md) · [安装](../../docs/installation.md)

在 App 里和 Persona 实时语音对话（可选实时数字人），并在 hub 上做会议转写，语音来自**你自己的 GPT-Live 兼容实时服务**或 OpenAI 兼容的 STT + Chat LLM + TTS 流水线。这是 hub 原内置 `voice` 扩展（`personad voice`，hub 的 `server/internal/modules/voice`）的官方扩展包：ID、贡献点、密钥和设置都与内置相同，程序用官方 Go SDK 构建。1.3.0 版把独立扩展包与 `port.json` 的 `source` 处记录为 1.2.25 的内置语音模块收敛到功能等价。

需要 hub 构建号 `202612191956` 或更新（`engines.persona`）：这样的 hub 会向具名扩展令牌开放事件 socket（`GET /api/v1/ws`）和通话报告路由，认识 `style.read`（自 `202612101205` 起）和 `todos.read`，并给本包相应的具名 hub 权限。

| 扩展点 | 贡献 | 行为 |
| --- | --- | --- |
| `voice` | `voice` | App 的通话：`GET /ws`（通话协议 1 和 2）、`GET /info`（能力：target、runs、asks、resume、suspend、speak、meeting、meeting_duplex、hold、dictation、reply、call、playout）、`GET /models`、`GET /voices`、`POST /speak`，以及 `GET /avatar/ws`（协商了数字人的通话的画面）。 |
| `transcription` | `gpt-live` | hub 上的会议转写任务（`GET /transcription/gpt-live/ws`、`…/info`），实时与回放。 |

通话里的任务通过 hub 的 `/api/v1/ws` 事件 socket（与内置相同的 socket 链接：`agent.changed` 以及会话、条目、卡片和 `live_calls` 更新）跟随主人的对话。三端 App 按类型找运行中的 `voice` 扩展，不需要改客户端。

## 设置

1. 准备一个 GPT-Live 兼容的实时服务地址（`wss://<主机>/v1/live`；`codex` 和 OpenAI `realtime` 协议也可以）、一个 `pipeline` 地址（`http(s)://<主机>/v1`，带 OpenAI 兼容的 STT、Chat Completions 和流式 TTS），或通过 `pipeline` 协议使用 DeepSeek 语音接口（`stt_format`/`tts_format` 选 `deepseek`）。
2. 安装扩展，填「服务地址」，把 Key 粘到「API Key」。Key 是必填密钥：没存之前 hub 显示「需要设置」，不启动扩展。本地免密/内网端点和 `pipeline` 可以不带 Key。
3. `pipeline` 通话还要填 `stt_url`（可选 `stt_model`、`stt_format`、`stt_key`）和流式 TTS 地址（`tts_url`，OpenAI 兼容的 `…/v1/audio/speech`；可选 `tts_model`、`tts_format`、`tts_default_voice`、`tts_sample_rate`、`tts_send_language`、`tts_key`）。
4. 可选：实时数字人（docs/assistant/voice.md「Avatar」）：数字人服务的启动地址（`avatar_url`，LiveKit 数字人参与者服务；`avatar_dialect` 为 `generic`）、它的可选 Key（`avatar_key`）、LiveKit 服务器（`avatar_room_url`，`ws://` 或 `wss://`）及其 API Key 和 Secret（`avatar_room_api_key`、`avatar_room_api_secret`），还可以填 `avatar_id`、`avatar_video`（默认 `720@25`，也可以 `448x768@25`）、`avatar_listen` 和 `avatar_listen_models`。`avatar_url`、`avatar_room_url` 和两个 LiveKit 密钥都设好时数字人才开；倾听反应还需要打开 `avatar_listen` 且模型在列表里。扩展通过 WebRTC 进房间，所以要用数字人就不能在沙箱里运行；云端数字人服务也必须能连到这个 LiveKit 服务器。
5. 可选：通话存档 `archive_machine`（电脑 ID）和 `archive_dir`（`~/…` 或绝对路径，默认 `~/PersonaCalls`），保留内置的 Markdown 通话存档设置（写入仍需见「差异」中的宿主接缝）。

每个 Key 只发给它自己的地址：`key` 发给 `url`，`stt_key` 发给 `stt_url`，`tts_key` 发给 `tts_url`，`avatar_key` 发给 `avatar_url`。LiveKit 的 API Key 和 Secret 从不离开本机：只在本机给每通电话的房间签发进入凭证。

## 权限

不要 hub 完整令牌（`hub_api`）。只要下面这些具名权限：

| 权限 | 用途 |
| --- | --- |
| `kb.read` | `search_knowledge`、`voice_kb_get`、主题（`GET /api/v1/kb-search`、`/api/v1/kb/…`） |
| `agents.read` | 绑定的对话、它的记录、卡片和分诊开关；`/api/v1/ws` 事件 socket |
| `agents.control` | 发出交代的任务、回答卡片、停止；上报和结束本扩展的通话 |
| `machines.read` | 电脑的名字和是否在线 |
| `assistant.ask` | 主对话（在哪台电脑、新开一个） |
| `style.read` | 通话用的语气卡和助手的名字（`GET /api/v1/style/resolve`，只读） |
| `todos.read` | 绑定通话快照里的未完成待办（`GET /api/v1/tasks`、`/api/v1/modules/personal-todos/items`，兜底 `/api/v1/todos`） |

出网：清单里只列你在 `url`、`stt_url`、`tts_url`、`avatar_url` 和 `avatar_room_url` 里写的地址（`config:<字段>:http`：自己网络里的服务可以用 `ws://` 和 `http://`）。这些条目只在扩展于沙箱里运行时才强制执行，那时 hub 的出网代理是它唯一的出口；关了沙箱（数字人就需要关）时没有东西把它限制在这些地址里。数字人的音视频通过 WebRTC 走 LiveKit 服务器，沙箱的出网代理不转发。

1.3.0 比 1.1.7 多要一个 hub 权限（`todos.read`）、一个出网设置（`stt_url`）和一个可选密钥（`stt_key`），所以从 1.1.7 升级要主人重新同意。更早的版本：1.1.7 要的权限和 1.1.1 一样；1.1.1 比 1.0.1 多要了 `style.read` 和两个数字人地址；从 1.1.1 起还有三个可选数字人密钥（`avatar_key`、`avatar_room_api_key`、`avatar_room_api_secret`）。

## 与内置的差异及宿主接缝

本包用扩展的具名令牌运行，看到的和任何扩展一样。内置的大部分能力现已移植（pipeline/DeepSeek 语音格式、按上游的流式 TTS、聊天自定义头和附加字段、火山引擎协议修正、会议连续通话、倾听反应、数字人控制/表情、播放进度上报、进行中通话登记与来源设备、快照刷新、快捷只读工具和主动外呼逻辑）。剩余差异如下，标 **接缝** 的需要很小的宿主接口才能补齐：

1. 专题（如健康空间）里的对话不能通话；私密卡不播报，也不能用语音代答。
2. 通话发给主对话的话，不再算作你本人的输入来参与「漏回复找回」（hub 对扩展令牌的语义）。实时用户口述的委派会带上来自已验配对设备的 `X-Persona-Voice-Origin-Device`。
3. 别处来的一轮，只有内置的飞书机器人会说出名字，其余都说「别的渠道」（hub 的渠道列表不对扩展开放）。
4. **通话存档（宿主接缝）。** 内置的存档引擎已移植：通话中把完成的句子留在内存，挂断时按内置的格式（头信息、时间、角色）写成一份 Markdown，通过 `POST /api/v1/machines/{mid}/files/mkdir` 和 `…/files/write` 写入，并保留内置的重试/退避、待写上限和退出前冲刷；表单里的 `archive_machine`、`archive_dir` 保留并按原规则规范化。当前 hub 对扩展令牌关闭了 `/api/v1/machines/{mid}/files*` 整族路由（`voice_routes_scope_test.go` 的 closed family），所以真实 hub 会回 `403 permission_denied`，日志记「未写入」并丢弃（与内置的 4xx 处理一致）。**接缝**：宿主需要给语音扩展一个窄的存档写入能力（例如只允许在 `archive_dir` 下 create-only 的专用路由/权限，仍走节点写保护；或只对存档权限开放内置的 `/files/mkdir` + `/files/write`），并在本版发布后撤掉内置到扩展包的 `voiceArchiveSet` 保护；这里不改 Core。
5. **上游来源（宿主接缝）。** 设置表单是唯一用户配置来源；`key_file`、`key_command`、`ssh` 和 `fake` 协议仍只属于内置。当宿主把 `PERSONA_VOICE_HUB_CONFIG`、`PERSONA_VOICE_GATEWAY_CONFIG`、`PERSONA_VOICE_VOLC_CONFIG`、`PERSONA_VOICE_DEEPSEEK_CONFIG` 作为进程环境传入时，本包用与内置相同的 `Merge` 消费，能同样构造配额网关、火山引擎、hub.json 或自动 DeepSeek 上游。**接缝**：hub 的 `voiceSpec` 目前只给内置/替身追加这些环境变量；把它们也交给官方扩展包（`version >= 1.3.0`）即可启用自动上游，无需改包。DeepSeek 的流水线上游现在可以直接在表单配置（`dialect: pipeline`、DeepSeek 的 STT/TTS 地址、`stt_format`/`tts_format: deepseek`）。
6. 会议通话按会话行判断房间（`origin` 为 `meeting`、`origin_ref` 为录音）；会议已结束的房间（`409 meeting_ended`）按「不是会议房间」结束通话。
7. **会议里共享的资料只来自会议机器人。** 连续会议通话只从会议机器人在通话上发来的 `meeting_context` 知道会议里共享的文档、链接和图片。`GET /api/v1/recordings/{id}/artifacts` 对扩展令牌仍关闭，本包的 `meetingArtifacts` 返回空。**接缝**：如果不需要机器人也能做到，需要给语音扩展开放受限的录音共享资料只读路由/权限。
8. **主动外呼与日程提醒（宿主接缝）。** `mode: "call"` 和上下文包逻辑已移植，但 `GET /api/v1/assistant/calls/{id}` 仍只允许完整凭证，所以经本包的主动外呼会以 `call_unverified` 结束；`GET /api/v1/assistant/followups` 同样关闭，`schedule_list` 工具会报告读取失败而不是列出已安排的提醒。两者不影响普通通话，补齐需要窄的只读路由/权限。
9. 主人的语言取 hub 启动时给的（`initialize` 的 locale，事件 socket 的 hello 不覆盖它）；设置表单是中文（清单自己的文字，简体中文时显示），每个设置和密钥另有英文和日文（`l10n/`），用的是内置的措辞。
10. 没有 Key 时本包显示「需要设置」且不启动；内置是照常运行，在 `/info` 里说明。
11. 进行中通话、数字人倾听/控制、快照刷新、快捷只读工具（`voice_kb_get`、`voice_todo_list`、`voice_schedule_list`、状态/停止/答题卡控制）、播放进度上报和转写字幕尾段修正都与内置一致；构建号下限保证 socket 和通话路由可用。

## 移植保真

程序就是内置的代码。`tools/portcheck/check.sh` 对照 `port.json` 里记录的 persona 版本检查：133 个文件与 hub 的完全相同（只改 import 路径）；hub 私有包的最小副本（`internal/{channel,transcript,compat,nodeproto,prompts,i18n,lazyre,assistantwire,wireids}`）中 49 个文件的 463 个声明与 hub 逐字节相同；`internal/hubapi` 是 hub 的 `proto` 类型裁到只剩读到的字段（检查它恰好如此，并解码 hub 自己编码的夹具）；508 个模板和词条逐字节复制；其余每个文件都在表里写明改了什么、为什么（另有 11 个仅内置文件被弃用：假协议、ssh/key_command、模块壳和官方包记录）。`persona-extension.json` 的版本必须不低于该版本 `official_package.json` 的记录（1.3.0 >= 1.2.25）：独立发布可以为包内修正抬高版本，但绝不能低于移植来源的记录。`tools/portcheck/extract.sh` 重新生成副本；`tools/portcheck/hub-fixtures.sh` 重新生成 `testdata/hub`（hub 自己编码出的这些类型），由 `TestHubTypesDecodeHubFixtures` 解码检查。

## 开发

```sh
go -C extensions/voice test -race ./...
extensions/voice/tools/portcheck/check.sh   # 按 port.json 的版本取 persona，也可以传一个本地副本
scripts/extensions/package.sh voice
```
