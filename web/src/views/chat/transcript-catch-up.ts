import { getSession } from "../../lib/store";
import { buildBlocks, savedReply, type Block, type UserMessage } from "../../lib/turns";
import type { Item } from "../../lib/types";
import type { Transcript } from "./useTranscript";

const CATCH_UP_WINDOW_MS = 120_000;

// Give the normal echo time to arrive, then space the newest-page reads out over a slow turn.
const DELAYS = [2000, 4000, 8000, 16_000, 30_000, 45_000];

function catchUpNewest(
  owner: AbortSignal,
  started: number,
  expires: number,
  resolved: () => boolean,
  paused: () => boolean,
  read: (signal: AbortSignal) => Promise<boolean> | undefined,
  onDone?: () => void,
): void {
  const left = expires - Date.now();
  if (owner.aborted || left <= 0 || resolved()) { onDone?.(); return; }
  // Each target keeps its deadline. The transcript's gate serializes reads for overlapping targets.
  const controller = new AbortController();
  let attempt = 0;
  let timer: number;
  const clearWake = () => {
    document.removeEventListener("visibilitychange", wake);
    window.removeEventListener("online", wake);
  };
  const stop = () => {
    if (controller.signal.aborted) return;
    clearTimeout(timer);
    clearTimeout(deadline);
    clearWake();
    owner.removeEventListener("abort", stop);
    controller.abort();
    onDone?.();
  };
  const wake = () => {
    if (paused()) return;
    clearWake();
    void ask();
  };
  const ask = async () => {
    if (controller.signal.aborted) return;
    if (resolved() || Date.now() >= expires) { stop(); return; }
    if (paused()) {
      document.addEventListener("visibilitychange", wake);
      window.addEventListener("online", wake);
      return;
    }
    // An occupied gate skips this attempt. A failed read leaves the transcript in place.
    await read(controller.signal)?.catch(() => {});
    if (controller.signal.aborted) return;
    const delay = DELAYS[++attempt];
    if (delay === undefined || resolved()) { stop(); return; }
    timer = window.setTimeout(ask, delay);
  };
  const deadline = window.setTimeout(stop, left);
  timer = window.setTimeout(ask, Math.max(0, started + DELAYS[0] - Date.now()));
  owner.addEventListener("abort", stop, { once: true });
}

export type CatchUp = NonNullable<Transcript["catchUp"]>;

export function startCatchUp(
  owner: AbortSignal,
  started: number,
  delivery: number,
  liveVersion: () => number,
  items: () => Item[],
  paused: () => boolean,
  read: (signal: AbortSignal) => Promise<boolean> | undefined,
  resolved?: Parameters<CatchUp>[0],
  reply?: Parameters<CatchUp>[1],
) {
  catchUpNewest(owner, started, started + CATCH_UP_WINDOW_MS,
    () => Boolean(resolved?.(items())) || (!reply && liveVersion() !== delivery), paused,
    (signal) => {
      if (reply && liveVersion() !== delivery) {
        // Give live delivery this attempt. Keep the remaining attempts in case it goes quiet again.
        delivery = liveVersion();
        return;
      }
      if (!reply || reply.canRead()) return read(signal);
    }, reply?.onDone);
}

export interface EchoInput {
  inputId?: string;
}

interface SendRecovery {
  input: EchoInput;
  expires: number;
  timer: number;
  recovering?: boolean;
}

export interface RecoveryView {
  items: Item[];
  catchUp: Transcript["catchUp"];
  emptyUser?: UserMessage;
  episode: number;
  idle: boolean;
  notLive: boolean;
  watching: boolean;
  background: boolean;
  wide: boolean;
  detach: boolean;
}

export interface ChatRecoveryScope {
  active?: boolean;
  view?: RecoveryView;
  echoes?: Set<string>;
  removed?: Set<string>;
  recovery?: ReturnType<typeof createChatRecovery>;
}

/** The latest turn containing this send, including any input in a merged queued record. */
function sendHasReply(blocks: Block[], id: string, inputId?: string): boolean | undefined {
  for (let i = blocks.length - 1; i >= 0; i--) {
    const block = blocks[i];
    if (block.kind !== "turn") continue;
    const { users, ordered } = block.turn;
    const input = users.findLast((user) => !user.withdrawn && (user.client_msg_id === id || user.id === inputId));
    if (input) return Boolean(savedReply(ordered.slice(ordered.indexOf(input) + 1)));
  }
}

function createChatRecovery(scope: ChatRecoveryScope) {
  const sends = new Map<string, SendRecovery>();
  const accepted = new Set<string>();
  let emptyTarget: string | undefined;
  const forget = (id: string, send: SendRecovery) => {
    if (sends.get(id) !== send) return;
    clearTimeout(send.timer);
    sends.delete(id);
  };
  function sync() {
    const view = scope.view;
    if (!scope.active || !view?.catchUp) return;
    const { emptyUser, episode, background, wide, detach, catchUp, idle, notLive } = view;
    const blocksOf = (items: Item[]) => buildBlocks(items, background || detach, wide || detach, detach);
    // The empty-response fallback applies only to turns this view is not otherwise tracking.
    const target = emptyUser && !emptyUser.rawInput?.some((input) =>
      scope.echoes?.has(input.id) || (input.client_msg_id && accepted.has(input.client_msg_id)))
      ? `${episode}/${emptyUser.id}/${background}/${wide}/${detach}` : undefined;
    if (target !== emptyTarget) {
      emptyTarget = target;
      if (target) catchUp((items) => blocksOf(items).some((block) =>
        block.kind === "turn" && block.turn.users.some((user) => user.id === emptyUser?.id) && Boolean(savedReply(block.turn.ordered))));
    }
    if (!view.watching || !sends.size) return;
    const blocks = blocksOf(view.items);
    for (const [id, send] of sends) {
      if (!send.recovering && Date.now() >= send.expires) { forget(id, send); continue; }
      const reply = sendHasReply(blocks, id, send.input.inputId);
      if (reply && (idle || notLive)) { forget(id, send); continue; }
      if (reply !== false || send.recovering || (!idle && !notLive)) continue;
      // The echo has landed. Give its turn one window of its own to finish.
      clearTimeout(send.timer);
      send.recovering = true;
      const canRead = () => {
        const current = scope.view;
        return Boolean(current?.watching && (current.idle || current.notLive || notLive));
      };
      catchUp((items) => sends.get(id) !== send || (canRead() && sendHasReply(blocksOf(items), id, send.input.inputId) === true),
        { canRead, onDone: () => forget(id, send) });
    }
  }
  return {
    sync,
    accept(mid: string, sid: string, id: string, input: EchoInput, at: number, echoed?: () => boolean) {
      const key = id.toLowerCase();
      if (accepted.has(id) || scope.removed?.has(key) ||
          getSession(mid, sid)?.withdrawn_queued_ids?.some((value) => value.trim().toLowerCase() === key)) return;
      const expires = at + CATCH_UP_WINDOW_MS;
      const left = expires - Date.now();
      if (left <= 0) return;
      const send = { input, expires, timer: window.setTimeout(() => forget(id, send), left) };
      sends.set(id, send);
      accepted.add(id);
      if (echoed) scope.view?.catchUp?.(() => sends.get(id) !== send || echoed(), undefined, at);
      sync();
    },
    withdraw() {
      for (const [id, send] of sends) if (scope.removed?.has(id.toLowerCase())) forget(id, send);
    },
    dispose() {
      for (const [id, send] of sends) forget(id, send);
      scope.recovery = undefined;
    },
  };
}

export function chatRecovery(scope: ChatRecoveryScope) {
  if (scope.active) return scope.recovery ??= createChatRecovery(scope);
}
