// Typed client for the Overview's direction question outline (#38708; server/internal/assistantwire/overview_outline.go).
// The manager owns every rule (which tab a row is in, read at the current revision, day buckets, counts); the web
// only reads the answer and asks for changes. Parsing is tolerant: the optional timestamps (acked_at, cleared_at,
// updated_at) may be absent, null or "" (the wire is moving to omitzero), and every one of those means "not set".
import { api, ApiError } from "./api";
import { chosenManager, stampedHeaders } from "./manager-choice";

export const OUTLINE_PATH = "/assistant/overview-outline";

export type OutlineKind = "group" | "subgroup" | "question" | "task_ref";
export type OutlineSourceKind = "task" | "chat";
export type OutlineStatus = "concluded" | "in_progress" | "blocked" | "interrupted";
/** The five tabs, in display order. */
export const OUTLINE_VIEWS = ["all", "unread", "read", "active_blocked", "cleared"] as const;
export type OutlineView = (typeof OUTLINE_VIEWS)[number];
export type OutlineGroupBy = "direction" | "day";
export type OutlineDay = "today" | "yesterday" | "earlier";

export interface OutlineNode {
  id: string;
  directionId: string;
  parentId: string;
  sortOrder: number;
  activityDate: string;
  kind: OutlineKind;
  sourceKind: OutlineSourceKind;
  title: string;
  summary: string;
  status: OutlineStatus;
  sourceConversationId: string;
  sourceMessageAnchor: string;
  sourceTodoId: string;
  revision: number;
  read: boolean;
  ackedAt: string | null;
  clearedAt: string | null;
  userAdded: boolean;
  userLocked: boolean;
  updatedAt: string | null;
  children: OutlineNode[];
}

export interface OutlineSection {
  key: string;
  label: string;
  nodes: OutlineNode[];
}

export interface OutlineCounts {
  all: number;
  unread: number;
  read: number;
  active_blocked: number;
  cleared: number;
}

export interface OutlineAnswer {
  directionId: string | null;
  groupBy: OutlineGroupBy;
  view: OutlineView;
  today: string;
  sections: OutlineSection[];
  counts: OutlineCounts;
}

export interface OutlinePromptConfig {
  scope: string;
  customInstructions: string;
  requireExplicitSubject: boolean;
  inherited: boolean;
  inheritedFrom: string;
  updatedAt: string | null;
  effectivePrompt: string;
}

export interface OutlineNodeAdd {
  directionId: string;
  parentId?: string;
  groupTitle?: string;
  kind?: OutlineKind;
  sourceKind?: OutlineSourceKind;
  title: string;
  summary?: string;
  status?: OutlineStatus;
  sourceConversationId?: string;
  sourceMessageAnchor?: string;
  sourceTodoId?: string;
}

/** One PATCH /nodes/:id. Every edit locks the node (user_locked), so automatic summaries never undo it. parentId moves
 *  it under another group or subgroup of its direction; moveToRoot puts it at its direction's top level; sortOrder
 *  places it among its new siblings (lower first; ties fall back to creation order); kind turns a group into a
 *  subgroup or back (an item and a group never change into each other). */
export interface OutlineNodeEdit {
  title?: string;
  summary?: string;
  parentId?: string;
  moveToRoot?: boolean;
  sortOrder?: number;
  kind?: OutlineKind;
}

/** The prompt scope of the global default; any other scope is a direction id. */
export const OUTLINE_GLOBAL_SCOPE = "global";

type Json = Record<string, unknown>;

const KINDS: readonly OutlineKind[] = ["group", "subgroup", "question", "task_ref"];
const STATUSES: readonly OutlineStatus[] = ["concluded", "in_progress", "blocked", "interrupted"];

function str(v: unknown): string {
  return typeof v === "string" ? v : "";
}

function num(v: unknown): number {
  return typeof v === "number" && Number.isFinite(v) ? v : 0;
}

/** A wire time that may be missing, null, "" or Go's zero time: null for all of those. */
export function parseOutlineTime(v: unknown): string | null {
  if (typeof v !== "string" || v.trim() === "" || v.startsWith("0001-01-01")) return null;
  return Number.isNaN(Date.parse(v)) ? null : v;
}

function oneOf<T extends string>(v: unknown, set: readonly T[], fallback: T): T {
  return set.includes(v as T) ? (v as T) : fallback;
}

export function parseOutlineNode(raw: unknown): OutlineNode {
  const o = (raw && typeof raw === "object" ? raw : {}) as Json;
  return {
    id: str(o.id),
    directionId: str(o.direction_id),
    parentId: str(o.parent_id),
    sortOrder: num(o.sort_order),
    activityDate: str(o.activity_date),
    kind: oneOf(o.kind, KINDS, "question"),
    sourceKind: o.source_kind === "task" ? "task" : "chat",
    title: str(o.title),
    summary: str(o.summary),
    status: oneOf(o.status, STATUSES, "concluded"),
    sourceConversationId: str(o.source_conversation_id),
    sourceMessageAnchor: str(o.source_message_anchor),
    sourceTodoId: str(o.source_todo_id),
    revision: num(o.revision),
    read: o.read === true,
    ackedAt: parseOutlineTime(o.acked_at),
    clearedAt: parseOutlineTime(o.cleared_at),
    userAdded: o.user_added === true,
    userLocked: o.user_locked === true,
    updatedAt: parseOutlineTime(o.updated_at),
    children: Array.isArray(o.children) ? o.children.map(parseOutlineNode) : [],
  };
}

export function parseOutlineAnswer(raw: unknown): OutlineAnswer {
  const o = (raw && typeof raw === "object" ? raw : {}) as Json;
  const c = (o.counts && typeof o.counts === "object" ? o.counts : {}) as Json;
  return {
    directionId: typeof o.direction_id === "string" ? o.direction_id : null,
    groupBy: o.group_by === "day" ? "day" : "direction",
    view: oneOf(o.view, OUTLINE_VIEWS, "all"),
    today: str(o.today),
    sections: Array.isArray(o.sections)
      ? o.sections.map((s) => {
          const so = (s && typeof s === "object" ? s : {}) as Json;
          return { key: str(so.key), label: str(so.label), nodes: Array.isArray(so.nodes) ? so.nodes.map(parseOutlineNode) : [] };
        })
      : [],
    counts: { all: num(c.all), unread: num(c.unread), read: num(c.read), active_blocked: num(c.active_blocked), cleared: num(c.cleared) },
  };
}

export function parseOutlinePromptConfig(raw: unknown): OutlinePromptConfig {
  const o = (raw && typeof raw === "object" ? raw : {}) as Json;
  return {
    scope: str(o.scope) || OUTLINE_GLOBAL_SCOPE,
    customInstructions: str(o.custom_instructions),
    requireExplicitSubject: o.require_explicit_subject !== false,
    inherited: o.inherited === true,
    inheritedFrom: str(o.inherited_from),
    updatedAt: parseOutlineTime(o.updated_at),
    effectivePrompt: str(o.effective_prompt),
  };
}

/** What one read of the outline asks for. direction: undefined reads every direction; "" is the main conversation. */
export interface OutlineQuery {
  direction?: string;
  groupBy?: OutlineGroupBy;
  view?: OutlineView;
  tz?: string;
}

function localZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "";
  } catch {
    return "";
  }
}

export function outlineQuery(q: OutlineQuery): Record<string, string> {
  const out: Record<string, string> = {};
  if (q.direction !== undefined) out.direction_id = q.direction;
  if (q.groupBy) out.group_by = q.groupBy;
  if (q.view) out.view = q.view;
  const tz = q.tz ?? localZone();
  if (tz) out.tz = tz;
  return out;
}

/** The manager header for one request: the manager whose outline is on screen (a `?manager=` page, a conversation of
 *  another assistant), else the one picked in the switcher. */
function headers(manager?: string) {
  return stampedHeaders(manager || (chosenManager() ?? undefined));
}

function nodePath(id: string, tail = ""): string {
  return `${OUTLINE_PATH}/nodes/${encodeURIComponent(id)}${tail}`;
}

/** The zone query a write that stamps today's date (add) passes. */
function zoneQuery(): Record<string, string> | undefined {
  const tz = localZone();
  return tz ? { tz } : undefined;
}

/** Every method takes the manager whose outline is shown last; left out, the switcher's pick is asked. */
export const outlineClient = {
  async list(q: OutlineQuery, manager?: string): Promise<OutlineAnswer> {
    return parseOutlineAnswer(await api<unknown>(OUTLINE_PATH, { headers: headers(manager), query: outlineQuery(q), dedupe: false }));
  },
  async add(input: OutlineNodeAdd, manager?: string): Promise<OutlineNode> {
    const json: Json = { direction_id: input.directionId, title: input.title };
    if (input.parentId) json.parent_id = input.parentId;
    if (input.groupTitle?.trim()) json.group_title = input.groupTitle.trim();
    if (input.kind) json.kind = input.kind;
    if (input.sourceKind) json.source_kind = input.sourceKind;
    if (input.summary) json.summary = input.summary;
    if (input.status) json.status = input.status;
    if (input.sourceConversationId) json.source_conversation_id = input.sourceConversationId;
    if (input.sourceMessageAnchor) json.source_message_anchor = input.sourceMessageAnchor;
    if (input.sourceTodoId) json.source_todo_id = input.sourceTodoId;
    return parseOutlineNode(await api<unknown>(`${OUTLINE_PATH}/nodes`, { method: "POST", headers: headers(manager), json, query: zoneQuery() }));
  },
  async edit(id: string, edit: OutlineNodeEdit, manager?: string): Promise<OutlineNode> {
    const json: Json = {};
    if (edit.title !== undefined) json.title = edit.title;
    if (edit.summary !== undefined) json.summary = edit.summary;
    if (edit.parentId) json.parent_id = edit.parentId;
    if (edit.moveToRoot) json.move_to_root = true;
    if (edit.sortOrder !== undefined) json.sort_order = Math.trunc(edit.sortOrder);
    if (edit.kind) json.kind = edit.kind;
    return parseOutlineNode(await api<unknown>(nodePath(id), { method: "PATCH", headers: headers(manager), json }));
  },
  async ack(id: string, on: boolean, manager?: string): Promise<OutlineNode> {
    return parseOutlineNode(await api<unknown>(nodePath(id, "/ack"), { method: on ? "POST" : "DELETE", headers: headers(manager) }));
  },
  async clear(id: string, manager?: string): Promise<number> {
    return num((await api<Json>(nodePath(id, "/clear"), { method: "POST", headers: headers(manager) }))?.changed);
  },
  async restore(id: string, manager?: string): Promise<number> {
    return num((await api<Json>(nodePath(id, "/restore"), { method: "POST", headers: headers(manager) }))?.changed);
  },
  /** Clears every read item of one direction ("" the main conversation), or of all directions (undefined). */
  async clearRead(direction?: string, manager?: string): Promise<number> {
    const json: Json = direction === undefined ? {} : { direction_id: direction };
    return num((await api<Json>(`${OUTLINE_PATH}/clear-read`, { method: "POST", headers: headers(manager), json }))?.cleared);
  },
  async prompt(scope: string, manager?: string): Promise<OutlinePromptConfig> {
    return parseOutlinePromptConfig(await api<unknown>(`${OUTLINE_PATH}/prompt-config`, { headers: headers(manager), query: { scope }, dedupe: false }));
  },
  async putPrompt(scope: string, customInstructions: string, requireExplicitSubject: boolean, manager?: string): Promise<OutlinePromptConfig> {
    const json = { scope, custom_instructions: customInstructions, require_explicit_subject: requireExplicitSubject };
    return parseOutlinePromptConfig(await api<unknown>(`${OUTLINE_PATH}/prompt-config`, { method: "PUT", headers: headers(manager), json }));
  },
  async resetPrompt(scope: string, manager?: string): Promise<OutlinePromptConfig> {
    return parseOutlinePromptConfig(await api<unknown>(`${OUTLINE_PATH}/prompt-config`, { method: "DELETE", headers: headers(manager), query: { scope } }));
  },
};

export type OutlineClient = typeof outlineClient;

/** A write the hub refused before saving anything: its own answer with a 4xx status. A lost answer, a timeout (408),
 *  a proxy's page or a 5xx may come after the write was saved. */
export function outlineRefusedBeforeCommit(e: unknown): boolean {
  return e instanceof ApiError && e.isJson && e.status >= 400 && e.status < 500 && e.status !== 408;
}

export function isOutlineLeaf(n: Pick<OutlineNode, "kind">): boolean {
  return n.kind === "question" || n.kind === "task_ref";
}

/** Every leaf of a section's tree, in display order. */
export function outlineLeaves(nodes: readonly OutlineNode[]): OutlineNode[] {
  return nodes.flatMap((node) => (isOutlineLeaf(node) ? [node] : outlineLeaves(node.children)));
}

/** The row's stamp: HH:MM today, MM-DD HH:MM otherwise (the owner's local clock). It reads the row's last change and
 *  falls back to its activity date. */
export function outlineStamp(n: Pick<OutlineNode, "updatedAt" | "activityDate">, now: Date = new Date()): string {
  const pad = (v: number) => String(v).padStart(2, "0");
  if (n.updatedAt) {
    const at = new Date(n.updatedAt);
    const hm = `${pad(at.getHours())}:${pad(at.getMinutes())}`;
    const sameDay = at.getFullYear() === now.getFullYear() && at.getMonth() === now.getMonth() && at.getDate() === now.getDate();
    return sameDay ? hm : `${pad(at.getMonth() + 1)}-${pad(at.getDate())} ${hm}`;
  }
  const m = /^\d{4}-(\d{2})-(\d{2})$/.exec(n.activityDate);
  return m ? `${m[1]}-${m[2]}` : "";
}

/** The conversation address a row opens: its source conversation at its exact anchor. "" is the main conversation. */
export function outlineTarget(n: Pick<OutlineNode, "sourceConversationId" | "sourceMessageAnchor" | "directionId">): { conversation: string; at: string } {
  return { conversation: n.sourceConversationId || n.directionId, at: n.sourceMessageAnchor };
}

/** Drops the given leaves from a section's tree (an optimistic clear); groups left without children stay. */
export function withoutOutlineNodes(nodes: readonly OutlineNode[], ids: ReadonlySet<string>): OutlineNode[] {
  return nodes.filter((n) => !ids.has(n.id)).map((n) => (n.children.length ? { ...n, children: withoutOutlineNodes(n.children, ids) } : n));
}

/** Replaces one node of a tree by id (an optimistic ack or rename). */
export function patchOutlineNode(nodes: readonly OutlineNode[], id: string, patch: Partial<OutlineNode>): OutlineNode[] {
  return nodes.map((n) => (n.id === id ? { ...n, ...patch } : n.children.length ? { ...n, children: patchOutlineNode(n.children, id, patch) } : n));
}
