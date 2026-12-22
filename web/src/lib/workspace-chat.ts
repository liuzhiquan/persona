// Lightweight chat-worker helpers shared by ChatView (first screen) and the lazy right-hand workspace
// (lib/workspace.ts, views/WorkspaceTabs.tsx) so opening ChatView never pulls the workspace/sidepanel graph
// onto the first screen (#38730).
import type { AgentPhase } from "./agent-view-wire";
import { stateOf } from "./format";
import { taskChatAgents } from "./handoff";
import type { State } from "./store";
import type { Todo } from "./todos";

/** The Agent a Persona chat's workspace follows (D12): its session once known, and the to-do it works on, if any. */
export interface WorkspaceSubject {
  mid?: string;
  sid?: string;
  todo?: string;
  manager?: string;
}

/** One of a Persona chat's Agents: an Agent working on one of its to-dos. */
export interface ChatAgent {
  key: string;
  todo: Todo;
  mid: string;
  sid: string;
  label: string;
  cwd?: string;
  state?: AgentPhase;
}

const CHAT_AGENT_RANK: Partial<Record<AgentPhase, number>> = { needs_you: 0, working: 1 };

/** A Persona chat's to-dos: the ones it opened or supervises, of its manager (`fallbackManager` stands for a to-do that
 *  names none). The same rule as the chat's Tasks panel (views/chat/ConversationTasksPanel.tsx conversationTasks; a test
 *  holds them equal), kept here so neither ChatView nor the side panel loads that panel's chunk. */
export function chatTasks<T extends { manager?: string; origin?: string; supervision?: { supervisor?: string } | null }>(
  todos: readonly T[], sid: string, manager: string, fallbackManager: string,
): T[] {
  return todos.filter((todo) => (todo.manager ?? fallbackManager) === manager && (todo.origin === sid || todo.supervision?.supervisor === sid));
}

/** A Persona chat's Agents, the most pressing first: waiting for you, then working, then the rest, newest first. */
export function chatAgents(todos: readonly Todo[], sessions: State["sessions"]): ChatAgent[] {
  const list = todos.flatMap((todo) => {
    const agents = taskChatAgents(todo);
    return agents.map((a): ChatAgent => {
      const session = (sessions[a.machine_id] ?? []).find((x) => x.session_id === a.session_id);
      const own = session?.title || a.title || a.agent || "";
      return {
        key: `${a.machine_id}/${a.session_id}`, todo, mid: a.machine_id, sid: a.session_id, cwd: session?.cwd?.trim() || a.cwd?.trim(),
        label: agents.length > 1 && own ? `${todo.title} · ${own}` : todo.title, state: session ? stateOf(session) : undefined,
      };
    });
  });
  return list.sort((a, b) => (CHAT_AGENT_RANK[a.state!] ?? 2) - (CHAT_AGENT_RANK[b.state!] ?? 2) || Date.parse(b.todo.updated_at) - Date.parse(a.todo.updated_at));
}

type SubjectReader = (page: { mid: string; sid: string; persona?: true }) => WorkspaceSubject | undefined;
let readSubject: SubjectReader | undefined;

/** Registered by lib/workspace.ts once loaded; before that, no workspace subject exists in memory. */
export function registerWorkspaceSubjectReader(reader: SubjectReader) {
  readSubject = reader;
}

/** The Agent currently followed by `page`'s workspace, without loading lib/workspace.ts onto the first screen. */
export function workspaceSubjectOf(page: { mid: string; sid: string; persona?: true }): WorkspaceSubject | undefined {
  return readSubject?.(page);
}
