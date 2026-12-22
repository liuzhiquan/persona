// @vitest-environment jsdom
// A model write whose response never arrives cannot leave Apply busy or turn a guess into a confirmed value.
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { initI18n } from "../../i18n";
import { pastHub, setToken } from "../../lib/api";
import { reset, getSession, upsertSession } from "../../lib/store";
import type { Session } from "../../lib/types";
import { applyModes } from "./SessionDialogs";

const toast = vi.hoisted(() => vi.fn());
vi.mock("../../ui/atoms", async (load) => ({ ...await load<typeof import("../../ui/atoms")>(), toast }));

beforeEach(async () => {
  await initI18n("en");
  setToken("synthetic-mode-owner");
  reset();
  toast.mockClear();
  vi.useFakeTimers();
  vi.stubGlobal("fetch", vi.fn((_url: string, init?: RequestInit) => new Promise<Response>((_resolve, reject) => {
    init?.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")), { once: true });
  })));
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("rolls back an optimistic pick when the hub explicitly refuses it", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ code: "timeout", error: "Request timed out" }), { status: 502, headers: { "Content-Type": "application/json" } })));
  const session = { machine_id: "m", session_id: "s", title: "Probe", status: "idle", model: "old-model" } as Session;
  upsertSession(session);
  await expect(applyModes(() => session, { model: "new-model" })).resolves.toBe(false);
  expect(getSession("m", "s")?.model).toBe("old-model");
  expect(toast).toHaveBeenCalledWith("Couldn't change: The request timed out. The computer may be busy or the network unstable. Check whether it went through, then try again later.", "error");
  expect(toast).not.toHaveBeenCalledWith(expect.stringContaining("may have been applied"), "error");
});

it.each([{ applied: "queued" }, { queued: true }])("retains both confirmed values on a deferred Codex reply %o", async (answer) => {
  const s = { machine_id: "m", session_id: "s", agent: "codex", model: "original", effort: "high" } as Session;
  upsertSession(s);
  vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(Response.json(answer)).mockResolvedValueOnce(Response.json({ applied: "now" })));
  const next = { model: "other", effort: "low" };
  await applyModes(() => s, next);
  expect(getSession("m", "s")).toMatchObject({ model: "original", effort: "high", pending_model: next });
  await applyModes(() => s, { model: "original", effort: "high" });
  expect(getSession("m", "s")?.pending_model).toBeUndefined();
});

it("keeps the last confirmed model visible on an unconfirmed write", async () => {
  const session = { machine_id: "m", session_id: "s", title: "Probe", status: "idle", model: "old-model" } as Session;
  upsertSession(session);
  let result: boolean | "pending" = "pending";
  void applyModes(() => session, { model: "new-model" }).then((ok) => { result = ok; });
  await vi.advanceTimersByTimeAsync(pastHub(90_000) - 1);
  expect(result).toBe("pending");
  await vi.advanceTimersByTimeAsync(1);
  expect(result).toBe(false);
  expect(getSession("m", "s")?.model).toBe("old-model");
  expect(toast).toHaveBeenCalledWith("The Persona server didn't confirm the change within 95 seconds. It may have been applied; check the current settings before trying again.", "error");
});

it("toasts next-start confirmation and reconciles session when node answers applied=resume", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ ok: true, changed: true, applied: "resume" }), { status: 200, headers: { "Content-Type": "application/json" } })));
  const session = {
    machine_id: "m",
    session_id: "s",
    title: "Stopped",
    agent: "claude",
    status: "offline",
    state: "offline",
    permission_mode: "default",
    capabilities: { read: true, terminal: true },
  } as Session;
  upsertSession(session);
  await expect(applyModes(() => getSession("m", "s") ?? session, { permission_mode: "bypassPermissions", model: "claude-opus-4-6", effort: "high" })).resolves.toBe(true);
  const updated = getSession("m", "s");
  expect(updated?.permission_mode).toBe("bypassPermissions");
  expect(updated?.requested_model).toBe("claude-opus-4-6");
  expect(updated?.effort).toBe("high");
  expect(updated?.bypass_pending).toBeUndefined();
  expect(toast).toHaveBeenCalledWith("Saved. Takes effect on next start.");
});

// A model picked while the Agent works waits for its turn (#38181): drawn as pending_model, the model it runs kept.
it("draws a queued model as pending, keeps it when queued, drops it on cancel, and puts it back when refused", async () => {
  const sent: unknown[] = [];
  const answers = [{ ok: true, queued: true }, { ok: true, cancelled: true }];
  vi.stubGlobal("fetch", vi.fn(async (_url: string, init?: RequestInit) => {
    sent.push(JSON.parse(String(init?.body)));
    const answer = answers.shift();
    return answer
      ? new Response(JSON.stringify(answer), { status: 200, headers: { "Content-Type": "application/json" } })
      : new Response(JSON.stringify({ code: "busy", error: "Antigravity session is busy" }), { status: 409, headers: { "Content-Type": "application/json" } });
  }));
  upsertSession({ machine_id: "m", session_id: "s", title: "Probe", status: "working", model: "old-model" } as Session);
  const latest = () => getSession("m", "s")!;
  await expect(applyModes(latest, { model: "new-model", effort: "high", queue: true })).resolves.toBe(true);
  expect(latest()).toMatchObject({ model: "old-model", pending_model: { model: "new-model", effort: "high" } });
  await expect(applyModes(latest, { cancel_queued_model: true })).resolves.toBe(true);
  expect(latest().pending_model).toBeUndefined();
  await expect(applyModes(latest, { model: "new-model", queue: true })).resolves.toBe(false);
  expect(latest().pending_model).toBeUndefined();
  expect(sent).toEqual([{ model: "new-model", effort: "high", queue: true }, { cancel_queued_model: true }, { model: "new-model", queue: true }]);
});

it("draws a queued pick the session took at once (no queued in the answer) as its model", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ ok: true }), { status: 200, headers: { "Content-Type": "application/json" } })));
  upsertSession({ machine_id: "m", session_id: "s", title: "Probe", status: "working", model: "old-model" } as Session);
  await expect(applyModes(() => getSession("m", "s")!, { model: "new-model", queue: true })).resolves.toBe(true);
  expect(getSession("m", "s")).toMatchObject({ model: "new-model" });
  expect(getSession("m", "s")?.pending_model).toBeUndefined();
});


it("serializes an elevation and its cancellation without touching the approval or the next model", async () => {
  const s = { machine_id: "m", session_id: "approval", agent: "claude", pane_id: "p1", state: "needs_you", status: "blocked",
    permission_mode: "default", pending_interactions: 1, pending_model: { model: "next", effort: "high" } } as Session;
  upsertSession(s);
  const latest = () => getSession("m", "approval")!;
  let first!: (response: Response) => void;
  const calls: object[] = [];
  vi.stubGlobal("fetch", vi.fn(async (_url: string, init: RequestInit) => {
    calls.push(JSON.parse(String(init.body)));
    if (calls.length === 1) return new Promise<Response>((resolve) => { first = resolve; });
    return Response.json({ applied: "now" });
  }));
  const elevate = applyModes(latest, { permission_mode: "bypassPermissions" });
  const cancel = applyModes(latest, { permission_mode: "default" });
  await vi.advanceTimersByTimeAsync(1);
  expect(calls).toEqual([{ permission_mode: "bypassPermissions" }]);
  expect(latest().permission_mode).toBe("default");
  first(Response.json({ applied: "restart" }));
  await Promise.all([elevate, cancel]);
  expect(calls).toEqual([{ permission_mode: "bypassPermissions" }, { permission_mode: "default" }]);
  expect(latest()).toMatchObject({ permission_mode: "default", pending_interactions: 1, pending_model: s.pending_model });
  expect(latest().pending_permission_mode).toBeUndefined();
  expect(latest().bypass_pending).toBeFalsy();
});

it("keeps the real mode and effort after queued replies and after a failed replacement", async () => {
  const s = { machine_id: "m", session_id: "busy", agent: "claude", pane_id: "p1", state: "needs_you", status: "blocked",
    permission_mode: "bypassPermissions", bypass_available: true, effort: "low", pending_interactions: 1 } as Session;
  upsertSession(s);
  const latest = () => getSession("m", "busy")!;
  const fetch = vi.fn().mockResolvedValueOnce(Response.json({ applied: "queued", permission_mode: "bypassPermissions" }))
    .mockResolvedValueOnce(Response.json({ pending_effort: "high" }))
    .mockResolvedValueOnce(Response.json({ error: "unavailable" }, { status: 409 }));
  vi.stubGlobal("fetch", fetch);
  expect(await applyModes(latest, { permission_mode: "default" })).toBe(true);
  expect(await applyModes(latest, { effort: "high" })).toBe(true);
  expect(await applyModes(latest, { permission_mode: "auto" })).toBe(false);
  expect(latest()).toMatchObject({ permission_mode: "bypassPermissions", pending_permission_mode: "default", effort: "low", pending_effort: "high", pending_interactions: 1 });
  expect(JSON.parse(fetch.mock.calls[1][1].body)).toEqual({ effort: "high", queue_effort: true });
});


it("discards unsent elevations behind a slow effort change and clears all resolved targets on refresh", async () => {
  const s = { machine_id: "m", session_id: "repeat", agent: "claude", pane_id: "p", state: "needs_you", status: "blocked",
    permission_mode: "default", effort: "low", pending_interactions: 1 } as Session;
  upsertSession(s);
  const latest = () => getSession("m", "repeat")!;
  let finish!: (value: Response) => void;
  const fetch = vi.fn().mockImplementationOnce(() => new Promise<Response>((resolve) => { finish = resolve; }))
    .mockResolvedValueOnce(Response.json({ applied: "queued" }));
  vi.stubGlobal("fetch", fetch);
  const first = applyModes(latest, { effort: "high" });
  const edits = ["bypassPermissions", "default", "bypassPermissions", "acceptEdits"].map(permission_mode => applyModes(latest, { permission_mode }));
  finish(Response.json({ pending_effort: "high" }));
  await expect(Promise.all([first, ...edits])).resolves.toEqual([true, false, false, false, true]);
  expect(fetch.mock.calls.map(([, options]) => JSON.parse(options.body))).toEqual([{ effort: "high", queue_effort: true }, { permission_mode: "acceptEdits" }]);
  expect(latest()).toMatchObject({ pending_permission_mode: "acceptEdits", permission_mode: "default", pending_effort: "high", pending_interactions: 1 });
  upsertSession({ ...latest(), permission_change_failed: true, pending_model: { model: "target" } });
  upsertSession({ ...s, permission_mode: "acceptEdits", model: "target", effort: "high" }, { undelivered: true });
  for (const key of ["pending_permission_mode", "permission_change_failed", "pending_model", "pending_effort", "bypass_pending"] as const) expect(latest()[key]).toBeUndefined();
});

it("does not revive a deferred elevation on a late reply after the authoritative row has dropped it", async () => {
  const s = { machine_id: "m", session_id: "late", agent: "claude", pane_id: "p", state: "needs_you", status: "blocked",
    permission_mode: "default", pending_interactions: 1 } as Session;
  upsertSession(s);
  let finish!: (value: Response) => void;
  vi.stubGlobal("fetch", () => new Promise<Response>((resolve) => { finish = resolve; }));
  const submit = applyModes(() => s, { permission_mode: "bypassPermissions" });
  upsertSession(s, { undelivered: true });
  finish(Response.json({ applied: "restart" }));
  await submit;
  expect(getSession("m", "late")?.bypass_pending).toBeUndefined();
  expect(getSession("m", "late")?.permission_mode).toBe("default");
});
