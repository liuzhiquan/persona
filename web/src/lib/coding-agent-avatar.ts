// Contact-style identity and hosting-engine badge resolution for coding Agents (Web).
// Pure data helpers: reusable from Agents list rows, session headers, and future mixed contact feeds. Loaded with the
// first avatar (ui/coding-agent-avatar-parts.tsx), not on every first screen (#18057).
import { t } from "../i18n";
import { agentLetter, agentName, isMarked, markId, sessionAgent, type MarkedAgent } from "./agent-kind";
import { paneHost } from "./agent-groups";
import { codingAgentLetter } from "./coding-agent-letter";
import { ENGINE_NAMES, engineName } from "./engine-names";
import type { Machine, Session } from "./types";

export type CodingAgentAvatarSession = Pick<
  Session,
  "agent" | "agent_label" | "launcher" | "model" | "source_kind" | "source_instance_id" | "host" | "space_kind" | "pane_id" | "agent_surface"
>;

export const KNOWN_HOSTING_ENGINES = [
  "orca", "herdr", "herdr-core", "paseo", "t3code", "cindy", "tern", "rex", "botmux",
] as const;

export type KnownHostingEngine = (typeof KNOWN_HOSTING_ENGINES)[number];
const KNOWN_SET: ReadonlySet<string> = new Set(KNOWN_HOSTING_ENGINES);

export interface ModelVendorMark {
  id: MarkedAgent;
  label: string;
}

export interface CodingAgentAvatarIdentity {
  mark: MarkedAgent | null;
  letter: string;
  label: string;
  model?: string;
}

export interface HostingEngineBadgeInfo {
  id: string;
  kind: KnownHostingEngine | "custom";
  name: string;
  letter: string;
}

const MODEL_VENDORS: readonly [RegExp, MarkedAgent, string][] = [
  [/(?:^|\/)(?:anthropic\/|claude[^/]*$)/, "claude", "Claude"],
  [/(?:^|\/)(?:openai\/|(?:gpt|chatgpt|codex|o[134](?:$|-|\.))[^/]*$)/, "codex", "OpenAI"],
  [/(?:^|\/)gemini/, "gemini", "Gemini"],
  [/(?:^|\/)deepseek/, "dsh", "DeepSeek"],
  [/(?:^|\/)(?:moonshot\/|kimi)/, "kimi", "Kimi"],
  [/(?:^|\/)(?:xai\/|grok)/, "grok", "Grok"],
];

export function resolveModelVendorMark(model: string | undefined | null): ModelVendorMark | undefined {
  const raw = (model ?? "").trim().toLowerCase().replace(/\[[^\]]*\]$/, "").split(":", 1)[0].trim();
  if (!raw) return undefined;
  const hit = MODEL_VENDORS.find(([re]) => re.test(raw));
  return hit ? { id: hit[1], label: hit[2] } : undefined;
}

export function resolveCodingAgentAvatar(s: CodingAgentAvatarSession): CodingAgentAvatarIdentity {
  const { agent, label } = sessionAgent(s);
  const id = markId(agent, label);
  const marked = isMarked(id);
  const vendor = resolveModelVendorMark(s.model);
  const explicit = agentName(agent, label?.trim() || (marked ? t(`agent-mark.${id}`) : undefined));
  const model = s.model?.trim() || undefined;

  // Known Agent/harness identity always wins so switching models never changes the session icon (Principle 5).
  // Only fall back to model vendor when the Agent itself is unrecognized (or bare Paseo without a branded launcher/label).
  if (marked && (agent !== "paseo" || isMarked(markId(s.launcher, label)))) {
    return { mark: id, letter: agentLetter(explicit), label: explicit, model };
  }
  if (vendor) {
    return { mark: vendor.id, letter: agentLetter(vendor.label), label: vendor.label, model };
  }
  return codingAgentLetter(s);
}

export function resolveHostingEngine(
  s: CodingAgentAvatarSession,
  machine?: Pick<Machine, "engines">,
): HostingEngineBadgeInfo | null {
  const host = s.host?.trim().toLowerCase();
  const space = s.space_kind?.trim().toLowerCase();
  const pane = paneHost(s.pane_id).toLowerCase();
  const rt = s.source_kind === "runtime" ? s.source_instance_id?.trim().toLowerCase() : "";
  const surface = s.agent_surface?.trim().toLowerCase();
  const id = host
    || (space && KNOWN_SET.has(space) ? space : "")
    || pane
    || (rt && (KNOWN_SET.has(rt) || ENGINE_NAMES[rt]) ? rt : "")
    || (surface === "t3code" ? "t3code" : "");
  if (!id) return null;
  const kind: KnownHostingEngine | "custom" = KNOWN_SET.has(id) ? (id as KnownHostingEngine) : "custom";
  const name = engineName(id, machine);
  return { id, kind, name, letter: agentLetter(name) };
}

export function codingAgentAvatarLabel(
  avatar: Pick<CodingAgentAvatarIdentity, "label">,
  engine: Pick<HostingEngineBadgeInfo, "name"> | null,
): string {
  return engine ? `${avatar.label} · ${engine.name}` : avatar.label;
}
