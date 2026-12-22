// What a task's at-a-glance card says (#38647, docs/assistant/unified-entry.md "Task details"): one plain sentence on
// whether it started and what holds it, who does it, and how far it is. The side panel (a To-dos row) and the Tasks page
// (a Core task) read their own facts into the same GlanceState, so the same state says the same words in both. A fact
// nobody sent is left out, never guessed. Pure: no store, no clock of its own (views/assistant/TaskGlance.tsx draws it).
import { formatDate, t } from "../i18n";
import { agentName, sessionAgent } from "./agent-kind";
import type { PlanTask } from "./feed";
import { ago, baseName } from "./format";
import { modelDisplayName } from "./model-display";
import { reviewState, type Supervision } from "./supervision";
import { checklist } from "./supervision-more";
import { waitSummary } from "./state-label-more";
import type { CoreTaskNeedsKind, TaskPlannedRun } from "./task-core-wire";
import { taskWait } from "./task-wait-info";
import { isCancelled, todoDueBy, todoDueDay, type Todo, type TodoAgent, type TodoStatus } from "./todos";
import type { Machine, Session } from "./types";

export type GlanceTone = "working" | "attention" | "danger" | "success" | "idle";
/** What the owner is asked: a To-dos view's ask kind or a Core task's, the same words. */
export type GlanceAsk = CoreTaskNeedsKind | undefined;

/** Where a task is now. `begun`: an Agent has worked on it, so a wait no longer reads "not started". */
export type GlanceState =
  | { kind: "not_started"; handed: boolean }
  | { kind: "queued" }
  | { kind: "starting"; since?: string }
  | { kind: "prerequisite"; begun: boolean; id?: string; title: string; more: number; since?: string }
  | { kind: "waiting"; begun: boolean; what: string; since?: string }
  | { kind: "working" }
  | { kind: "background" }
  | { kind: "reviewing" }
  | { kind: "offline"; machine: string; since?: string }
  | { kind: "needs_you"; ask: GlanceAsk; since?: string }
  | { kind: "verify" }
  | { kind: "start_failed"; reason?: string; at?: string }
  | { kind: "interrupted" }
  | { kind: "usage_limit"; resets?: string }
  | { kind: "stopped" }
  | { kind: "finished" }
  | { kind: "someday" }
  | { kind: "done"; at?: string }
  | { kind: "cancelled"; at?: string }
  | { kind: "superseded"; text: string };

export interface GlanceStatus {
  tone: GlanceTone;
  icon: string;
  text: string;
  detail?: string;
}

export interface GlanceWho {
  /** "Claude Code", "Codex": the Agent's own name. */
  runtime: string;
  model?: string;
  machine?: string;
  offline?: boolean;
  folder?: string;
  /** Other Agents working on it. */
  more: number;
  /** Nobody works on it yet: who will, or was to when the start failed. */
  planned?: "will" | "was";
}

export interface TaskGlance {
  state: GlanceState["kind"];
  status: GlanceStatus;
  who?: GlanceWho;
  /** Criteria met of all; absent without criteria. */
  checks?: { met: number; total: number };
  due?: { text: string; over: boolean };
}

/** What the card reads besides the task itself. */
export interface GlanceContext {
  now: number;
  machines: readonly Pick<Machine, "id" | "name" | "online" | "last_seen">[];
  session: (machine: string, session: string) => Session | undefined;
}

/** A running task whose Agent showed nothing for this long says so: long enough that a slow test run or build does not. */
export const GLANCE_QUIET_MS = 20 * 60_000;

const MINUTE = 60_000;
const DAY = 86_400_000;

/** "3 hours": how long, in one unit. */
export function glanceSpan(ms: number): string {
  const minutes = Math.floor(Math.max(0, ms) / MINUTE);
  if (minutes < 1) return t("task-wait.just_now");
  if (minutes < 60) return t("task-wait.minutes", { count: minutes });
  if (minutes < 1440) return t("task-wait.hours", { count: Math.floor(minutes / 60) });
  return t("task-wait.days", { count: Math.floor(minutes / 1440) });
}

const time = (iso?: string): number | undefined => {
  const at = iso ? Date.parse(iso) : NaN;
  return Number.isFinite(at) && at > 0 ? at : undefined;
};

const waited = (since: string | undefined, now: number) => {
  const at = time(since);
  return at === undefined ? undefined : t("task-wait.waiting_age", { age: glanceSpan(now - at) });
};

const stamp = (iso?: string) => {
  const at = time(iso);
  return at === undefined ? undefined : formatDate(at, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
};

const joined = (...parts: (string | undefined | false)[]) => parts.filter(Boolean).join(" · ") || undefined;

/** What its Agent last said or did, from the report the server keeps and the live session when there is one. */
export interface GlanceProgress {
  step?: number;
  steps?: number;
  line?: string;
  activeAt?: string;
  reportedAt?: string;
}

export function glanceProgress(sup: Supervision | undefined, lead: Session | undefined): GlanceProgress {
  const p = sup?.progress;
  const said = p?.kind === "progress" ? p : undefined;
  return {
    step: said?.step || undefined,
    steps: said?.steps || undefined,
    line: said?.line?.trim() || lead?.plan?.current?.trim() || said?.text?.trim().split("\n")[0] || undefined,
    // a report is a sign of life too, and may be later than what the session list has
    activeAt: lead && [lead.activity_at || lead.updated_at, p?.at].filter((x) => time(x) !== undefined).sort((a, b) => time(b)! - time(a)!)[0],
    reportedAt: p?.at,
  };
}

/** Whether an ask has words of its own. One this build does not know, or that the card says as another state, reads as
 *  the owner being needed. A plain table, so the wire's own lists stay out of the first screen. */
const WORDED: Readonly<Record<CoreTaskNeedsKind, boolean>> = {
  question: true, plan: true, tool: true, secret: true, form: true, decision: true, signin: true, steps_proposed: true, duplicate: true, verify: false, retry: false,
};

const needsWords = (ask: GlanceAsk) => t(`task-glance.needs_${(ask && WORDED[ask] ? ask : "other") as Exclude<CoreTaskNeedsKind, "verify" | "retry"> | "other"}`);

/** The sentence and its small line. */
export function glanceStatus(state: GlanceState, progress: GlanceProgress, now: number): GlanceStatus {
  const reported = progress.reportedAt && t("task-glance.reported", { when: ago(progress.reportedAt, now) });
  const step = progress.step && progress.steps ? t("task-glance.step", { step: progress.step, steps: progress.steps }) : undefined;
  switch (state.kind) {
    case "not_started":
      return state.handed ? { tone: "idle", icon: "clock", text: t("task-glance.not_started") }
        : { tone: "idle", icon: "agent", text: t("task-glance.not_handed") };
    case "queued":
      return { tone: "idle", icon: "clock", text: t("task-glance.queued"), detail: t("task-glance.queued_detail") };
    case "starting":
      return { tone: "working", icon: "play", text: t("task-glance.starting"), detail: waited(state.since, now) };
    case "prerequisite": {
      const what = state.more ? t("task-glance.prerequisite_more", { title: state.title, count: state.more + 1 }) : t("task-glance.prerequisite", { title: state.title });
      return {
        tone: "idle", icon: "clock", text: state.begun ? what : t("task-glance.not_started_because", { what }), detail: waited(state.since, now),
      };
    }
    case "waiting":
      return { tone: "idle", icon: "clock", text: state.begun ? state.what : t("task-glance.not_started_because", { what: state.what }), detail: waited(state.since, now) };
    case "working": {
      const at = time(progress.activeAt);
      if (at !== undefined && now - at >= GLANCE_QUIET_MS) {
        return { tone: "working", icon: "clock", text: t("task-glance.quiet", { age: glanceSpan(now - at) }), detail: joined(step, progress.line) };
      }
      return {
        tone: "working", icon: "play", text: joined(t("task-glance.working"), step)!,
        detail: joined(progress.line, at !== undefined ? t("task-glance.active", { when: ago(progress.activeAt, now) }) : reported),
      };
    }
    case "background":
      return { tone: "idle", icon: "clock", text: t("task-glance.background"), detail: joined(step, progress.line) };
    case "reviewing":
      return { tone: "working", icon: "target", text: t("task-glance.reviewing"), detail: reported || undefined };
    case "offline":
      return { tone: "danger", icon: "monitor", text: t("task-glance.offline", { machine: state.machine }),
        detail: time(state.since) === undefined ? undefined : t("task-glance.offline_since", { when: ago(state.since, now) }) };
    case "needs_you":
      return {
        tone: "attention", icon: "hand", text: needsWords(state.ask),
        detail: time(state.since) === undefined ? undefined : t("task-glance.asked", { when: ago(state.since, now) }),
      };
    case "verify":
      return { tone: "attention", icon: "hand", text: t("task-glance.verify"), detail: reported || undefined };
    case "start_failed":
      return { tone: "danger", icon: "info", text: state.reason ? t("task-glance.start_failed_because", { reason: state.reason }) : t("task-glance.start_failed"),
        detail: stamp(state.at) };
    case "interrupted":
      return { tone: "danger", icon: "info", text: t("task-glance.interrupted"), detail: joined(step, progress.line) };
    case "usage_limit":
      return { tone: "working", icon: "clock", text: t("task-glance.usage_limit"),
        detail: time(state.resets) === undefined ? undefined : t("task-glance.usage_limit_until", { when: stamp(state.resets)! }) };
    case "stopped":
      return { tone: "idle", icon: "pause", text: t("task-glance.stopped"), detail: joined(step, reported) };
    case "finished":
      return { tone: "success", icon: "check", text: t("task-glance.finished"), detail: reported || undefined };
    case "someday":
      return { tone: "idle", icon: "clock", text: t("task-glance.someday") };
    case "done":
      return { tone: "success", icon: "check", text: joined(t("task-glance.done"), stamp(state.at))! };
    case "cancelled":
      return { tone: "idle", icon: "x", text: joined(t("task-glance.cancelled"), stamp(state.at))! };
    case "superseded":
      return { tone: "idle", icon: "check", text: state.text };
  }
}

/** The states with nothing left to do: no deadline to press, nobody to come. */
const CLOSED: ReadonlySet<GlanceState["kind"]> = new Set(["done", "cancelled", "superseded"]);

const folderOf = (cwd?: string) => baseName(cwd) || undefined;

/** Who works on it: the Agent in the lead (else the last one that did), and how many others work beside it. Before
 *  anyone does, who the plan names: `run` as the manager says it, else a plan the app has loaded. Absent when nobody is
 *  named. */
export function glanceWho(agents: readonly TodoAgent[], lead: Session | undefined, planned: PlanTask | undefined, state: GlanceState, ctx: GlanceContext, run?: TaskPlannedRun): GlanceWho | undefined {
  const machineOf = (id?: string) => {
    const m = id ? ctx.machines.find((row) => row.id === id) : undefined;
    return { machine: m?.name ?? (id || undefined), offline: m?.online === false || undefined };
  };
  const listed = agents.filter((a) => !a.dismissed_at && !a.start_error);
  const active = listed.filter((a) => !a.released_at);
  const agent = (lead && active.find((a) => a.session_id === lead.session_id && a.machine_id === lead.machine_id)) ?? active[0] ?? listed[0];
  if (agent) {
    const session = ctx.session(agent.machine_id, agent.session_id) ?? (lead?.session_id === agent.session_id ? lead : undefined);
    const named = session && sessionAgent(session);
    return {
      runtime: agentName(named?.agent ?? agent.agent, named?.label), model: modelDisplayName(session?.model) || undefined,
      ...machineOf(agent.machine_id), folder: folderOf(agent.cwd || session?.cwd), more: Math.max(0, active.length - 1),
    };
  }
  // a closed task has nobody to come, even when its plan named someone
  const runtime = !CLOSED.has(state.kind) && (run?.runtime || planned?.resolved?.runtime || planned?.resolved?.agent || planned?.launcher);
  if (!runtime) return undefined;
  return {
    runtime: agentName(runtime), model: modelDisplayName(run ? run.model : planned?.model) || undefined, ...machineOf(run?.machine_id ?? planned?.machine), folder: folderOf(planned?.cwd),
    more: 0, planned: state.kind === "start_failed" ? "was" : "will",
  };
}

/** The deadline, as far as it is: "3 hours left", "Due today", "Overdue by 2 hours"; none on a closed task. */
function dueOf(by: number | undefined, dayOnly: boolean, now: number): TaskGlance["due"] {
  if (by === undefined) return undefined;
  if (by < now) return { over: true, text: t("task-glance.due_over", { age: glanceSpan(now - by) }) };
  if (!dayOnly && by - now < DAY) return { over: false, text: t("task-glance.due_left", { age: glanceSpan(by - now) }) };
  if (new Date(by).toDateString() === new Date(now).toDateString()) return { over: false, text: t("task-glance.due_today") };
  return { over: false, text: t("task-glance.due_on", { when: formatDate(by, { month: "short", day: "numeric" }) }) };
}

/** The card of a state and the facts beside it. */
export function taskGlance(state: GlanceState, facts: { progress: GlanceProgress; who?: GlanceWho; met: number; total: number; dueBy?: number; dayOnly?: boolean }, now: number): TaskGlance {
  return {
    state: state.kind,
    status: glanceStatus(state, facts.progress, now),
    who: facts.who,
    checks: facts.total ? { met: facts.met, total: facts.total } : undefined,
    due: CLOSED.has(state.kind) ? undefined : dueOf(facts.dueBy, facts.dayOnly === true, now),
  };
}

export interface TodoGlanceFacts extends GlanceContext {
  status: TodoStatus;
  /** Its Agent in the lead, from the session lists. */
  lead?: Session;
  /** Its Agent is being started now. */
  starting?: boolean;
  /** Why its Agent did not start, in plain words, when no other works on it. */
  failure?: string;
  /** The plan's task it is, before an Agent works on it. */
  planned?: PlanTask;
  /** Another to-do took its work over, in words. */
  superseded?: string;
}

/** Where a To-dos row is: the manager's view first, then what the row and its Agents' sessions say. */
export function todoGlanceState(todo: Todo, facts: TodoGlanceFacts): GlanceState {
  const { status, now } = facts;
  const view = todo.view;
  if (facts.superseded) return { kind: "superseded", text: facts.superseded };
  if (isCancelled(todo)) return { kind: "cancelled", at: todo.cancelled_at ?? todo.done_at ?? undefined };
  if (status === "failed" || facts.failure || !todo.done_at && view?.reason === "failed_start") return { kind: "start_failed", reason: facts.failure, at: todo.done_at ?? undefined };
  if (todo.done_at) return { kind: "done", at: todo.done_at };
  if (reviewState(todo) === "user_check") return { kind: "verify" };
  const ask = view?.asks?.[0];
  if (view?.section === "needs_you" || view?.section === "can_wait" || status === "needs_you") {
    if (view?.reason === "verify" || ask?.kind === "verify") return { kind: "verify" };
    if (view?.reason === "interrupted" || view?.reason === "stopped_unfinished") return { kind: "interrupted" };
    return { kind: "needs_you", ask: ask?.kind as GlanceAsk, since: view?.since };
  }
  if (view?.reason === "starting") return { kind: "starting", since: view.since };
  if (status === "interrupted") return { kind: "interrupted" };
  if (status === "usage_limit" || view?.reason === "usage_limit") return { kind: "usage_limit", resets: view?.line?.args?.resets_at };
  if (reviewState(todo) === "pending_review") return { kind: "reviewing" };
  const agents = (todo.agents ?? []).filter((a) => !a.dismissed_at);
  const begun = agents.some((a) => !a.start_error);
  const wait = taskWait(todo, now);
  const since = wait?.since === undefined ? undefined : new Date(wait.since).toISOString();
  if (wait?.kind === "todo_handoff") {
    const open = (todo.prerequisites ?? []).filter((p) => !p.done);
    const title = wait.handoff?.title || wait.target || open[0]?.title;
    // before the plan's own word: a started plan holds this task until the other one is done
    if (title) return { kind: "prerequisite", begun, id: wait.handoff?.todo_id || undefined, title, more: Math.max(0, open.length - 1), since };
  }
  if (facts.starting) return { kind: "starting" };
  if (status === "queued") return { kind: "queued" };
  if (view?.reason === "background") return { kind: "background" };
  // Persona's own work on it, a recovery say, is work too: only a report under review is a review
  if (status === "working" || view?.reason === "persona_working") return { kind: "working" };
  if (todo.wait) return { kind: "waiting", begun, what: waitSummary(todo.wait, now), since };
  if (wait) return { kind: "waiting", begun, what: wait.target ? waitSummary({ kind: "parked", waiting_on: wait.target }, now) : wait.reason?.trim() || t("task-wait.kind_legacy"), since };
  if (status === "waiting") return { kind: "background" };
  const active = agents.filter((a) => !a.released_at && !a.start_error);
  const off = active.length ? facts.machines.find((m) => m.id === active[0].machine_id && m.online === false) : undefined;
  if (off && !facts.lead) return { kind: "offline", machine: off.name, since: off.last_seen };
  if (view?.reason === "deferred" || view?.section === "someday") return { kind: "someday" };
  if (status === "unread" || view?.phase === "ready") return { kind: "finished" };
  if (status === "follow_up" && begun) return { kind: "stopped" };
  return { kind: "not_started", handed: begun || !!facts.planned || !!todo.planned_run || !!todo.plan_id };
}

/** The card of a side panel's row; `state` when the row says it another way (features/tasks/glance.ts rowGlance). */
export function todoGlance(todo: Todo, facts: TodoGlanceFacts, state: GlanceState = todoGlanceState(todo, facts)): TaskGlance {
  const list = checklist(todo.supervision).filter((c) => c.mark !== "unchecked");
  return taskGlance(state, {
    progress: glanceProgress(todo.supervision, facts.lead), who: glanceWho(todo.agents ?? [], facts.lead, facts.planned, state, facts, todo.planned_run),
    met: list.filter((c) => c.mark === "met").length, total: list.length, dueBy: todoDueBy(todo), dayOnly: !todo.due_at && todoDueDay(todo) !== undefined,
  }, facts.now);
}
