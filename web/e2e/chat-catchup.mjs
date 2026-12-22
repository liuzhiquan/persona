// Main-chat catch-up evidence (#33472) against scripts/mock/mock_hub.py.
// MOCK_MANAGERS=1 MOCK_ASSISTANT_WORKING=1 web/e2e/capture/before-after.sh <before wt> <after wt> web/e2e/chat-catchup.mjs <out>
// The switches select the built-in manager and put its main chat (ASK1 on server) to work.
// Direct use: node web/e2e/chat-catchup.mjs <loopback origin> <out directory> before|after
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { crop, launch, open, outDir } from "./capture/browser.mjs";

const [origin, out, side] = process.argv.slice(2);
if (!/^http:\/\/(?:127\.0\.0\.1|localhost):\d+$/.test(origin ?? "") || !out || !["before", "after"].includes(side)) {
  console.error("usage: node web/e2e/chat-catchup.mjs <loopback origin> <out directory> before|after");
  process.exit(2);
}
outDir(out);
const resultPath = join(out, "results.json");
const earlier = side === "after" && existsSync(resultPath)
  ? JSON.parse(readFileSync(resultPath, "utf8")).filter((result) => result.side === "before") : [];
const results = [];
function check(name, ok, detail) {
  results.push({ side, name, ok: Boolean(ok), detail });
  console.log(`${ok ? "ok  " : "FAIL"} ${side} ${name}${detail === undefined ? "" : ` ${JSON.stringify(detail)}`}`);
}
const save = () => writeFileSync(resultPath, JSON.stringify([...earlier, ...results], null, 2) + "\n");
const watchdog = setTimeout(() => {
  check("180-second watchdog", false);
  save();
  process.exit(124);
}, 180_000);

const question = "Summarize the logs";
const answer = "All checks are green.";
const followUp = "Check the next run";
const noReply = "No response returned"; // chat-empty-response.no_response, English
const assistantPath = "/api/v1/assistant";
const socketPath = "/api/v1/ws";
const hello = { type: "hello", server_version: "mock", protocol: 1, features: ["app_ping"] };
const iso = (ms) => new Date(ms).toISOString();

async function routeSocket(ctx, initial) {
  if (typeof ctx.routeWebSocket === "function") {
    let socket;
    await ctx.routeWebSocket("**/*", (ws) => {
      const url = new URL(ws.url());
      if (url.origin !== origin.replace(/^http/, "ws") || url.pathname !== socketPath) return ws.close();
      socket = ws;
      // Keep the client's socket open locally. Drop hub traffic and client writes, including seen marks.
      ws.onMessage((raw) => {
        const { type, id } = JSON.parse(String(raw));
        if (type === "ping") ws.send(JSON.stringify({ type: "pong", id }));
      });
      ws.send(JSON.stringify(hello));
      ws.send(JSON.stringify(initial()));
    });
    return async (_page, frame) => {
      if (!socket) throw new Error("The mock WebSocket did not open");
      socket.send(JSON.stringify(frame));
    };
  }
  // Older Playwright: block the real socket in the page and provide the same local frames and pongs.
  await ctx.addInitScript(({ hello, sessions }) => {
    window.WebSocket = class {
      static OPEN = 1;
      readyState = 0;
      constructor() {
        const receive = (frame) => this.onmessage?.({ data: JSON.stringify(frame) });
        this.receive = receive;
        window.receiveCatchUpFrame = receive;
        queueMicrotask(() => {
          if (this.readyState !== 0) return;
          this.readyState = 1;
          this.onopen?.();
          receive(hello);
          receive(sessions);
        });
      }
      send(raw) {
        const { type, id } = JSON.parse(raw);
        if (type === "ping") queueMicrotask(() => this.receive({ type: "pong", id }));
      }
      close() { this.readyState = 3; }
    };
  }, { hello, sessions: initial() });
  return (page, frame) => page.evaluate((event) => window.receiveCatchUpFrame(event), frame);
}

async function capture(theme, moment) {
  const tag = `${theme}-${moment}`;
  const browser = await launch();
  try {
    // Old enough that the client's pickup grace cannot keep this turn working after the idle frame.
    const started = Date.now() - 70_000;
    const prefix = [
      { id: "u#0", seq: 10, role: "user", kind: "text", text: question, ts: iso(started) },
      { id: "a#thinking", seq: 11, role: "assistant", kind: "thinking", text: "Inspecting logs...", ts: iso(started + 1000) },
    ];
    let row, sessionFrame, deliver, idleAt, waitStarted, finalPage;
    const reads = { working: 0, confirming: 0, duringWaitMs: [] };
    const { page } = await open(browser, origin, "/persona", theme, { w: 1152, h: 820, lang: "en", setup: async (ctx) => {
      const seed = await ctx.request.get(`${origin}${assistantPath}`, {
        headers: { Authorization: "Bearer mock" }, maxRedirects: 0, timeout: 10_000,
      });
      if (!seed.ok()) throw new Error(`Mock assistant lookup returned ${seed.status()}`);
      const assistant = await seed.json();
      row = assistant.conversations.find((entry) => entry.session_id === assistant.main);
      if (row?.state !== "working") throw new Error("Start the mock with MOCK_MANAGERS=1 MOCK_ASSISTANT_WORKING=1");
      const mid = row.machine_id, sid = row.session_id;
      const itemsPath = `/api/v1/sessions/${encodeURIComponent(mid)}/${encodeURIComponent(sid)}/items`;
      sessionFrame = () => ({ type: "sessions", machine_id: mid, sessions: [row] });
      await ctx.route("**/*", async (route) => {
        const request = route.request(), { origin: from, pathname, searchParams: query } = new URL(request.url());
        if (from !== origin || pathname === "/sw.js" || pathname.startsWith("/mock/")) return route.abort();
        if (request.method() !== "GET" && request.method() !== "HEAD") return route.fulfill({ status: 403 });
        if (pathname === itemsPath) {
          const newest = query.has("turns") && !["after_seq", "before_seq", "through_seq"].some((key) => query.has(key));
          if (newest && waitStarted !== undefined) reads.duringWaitMs.push(Math.round(performance.now() - waitStarted));
          else if (newest && idleAt !== undefined) reads.confirming++;
          else if (newest) reads.working++;
          // Only newest-page reads can see the late items. All pages keep the same history token.
          const items = newest ? finalPage ?? prefix : [];
          const after = Number(query.get("after_seq"));
          return route.fulfill({ json: { history: "catchup", items, has_more: false,
            to_seq: items.at(-1)?.seq ?? after, ...(query.has("after_seq") ? { from_seq: after, more_after: false } : {}) } });
        }
        if (pathname === assistantPath || pathname === "/api/v1/sessions") {
          const response = await route.fetch({ maxRedirects: 0 });
          if (!response.ok()) return route.fulfill({ response });
          const json = await response.json();
          const field = pathname === assistantPath ? "conversations" : "sessions";
          // Echo the same working/idle row on HTTP reads without advancing its revision or updated_at.
          if (Array.isArray(json[field])) json[field] = json[field].map((entry) =>
            entry.machine_id === mid && entry.session_id === sid ? { ...entry, ...row } : entry);
          return route.fulfill({ status: response.status(), headers: { "cache-control": "no-store" }, json });
        }
        return route.continue();
      });
      deliver = await routeSocket(ctx, sessionFrame);
    } });

    const transcript = page.locator("[data-chat-content]");
    const text = (value) => transcript.getByText(value, { exact: true });
    const empty = text(noReply);
    const timeout = 10_000;
    // The IndexedDB chunk waits for the full catalog, which startup holds until the first messages,
    // user input, or a 10-second timeout. Release the gate before waiting for the transcript.
    await transcript.waitFor({ state: "attached", timeout });
    await page.keyboard.press("Shift");
    await text(question).waitFor({ timeout });
    await transcript.locator('[data-work-group="live"]').first().waitFor({ timeout });
    check(`${tag} starts on the working turn`, reads.working > 0 && await empty.count() === 0 && !await text(answer).isVisible());

    idleAt = Date.now();
    row = { ...row, state: "idle", status: "idle", state_since: iso(idleAt) };
    await deliver(page, sessionFrame());
    await empty.first().waitFor({ timeout });
    check(`${tag} confirms the empty turn after an idle reread`, reads.confirming > 0, { newestReads: reads.confirming });

    if (moment === "after-wait") {
      let navigations = 0;
      page.on("domcontentloaded", () => { navigations++; });
      finalPage = [...prefix,
        { id: "a#text", seq: 12, role: "assistant", kind: "text", text: answer, ts: iso(idleAt + 1) },
        // The new owner message is newer than the only idle frame, which belonged to the first turn.
        { id: "u2#0", seq: 13, role: "user", kind: "text", text: followUp, ts: iso(Math.max(Date.now(), idleAt + 2)) },
      ];
      waitStarted = performance.now();
      await page.waitForTimeout(20_000);
      const atMs = [...reads.duringWaitMs];
      const newestReads = atMs.length;
      const shown = { answer: await text(answer).isVisible(), followUp: await text(followUp).isVisible(), noReply: await empty.first().isVisible() };
      const expectedTranscript = side === "before"
        ? !shown.answer && !shown.followUp && shown.noReply
        : shown.answer && shown.followUp && !shown.noReply;
      check(`${tag} transcript after 20 seconds`, navigations === 0 && expectedTranscript, { ...shown, navigations });
      check(`${tag} newest-page reads during the wait`, side === "before" ? newestReads === 0 : newestReads > 0 && newestReads <= 6,
        { newestReads, atMs });
    }
    await crop(page, transcript, join(out, `${side}-${tag}.png`), 0);
    check(`${tag} transcript screenshot`, true);
  } finally {
    await browser.close();
  }
}

for (const theme of ["light", "dark"]) {
  for (const moment of ["confirmed", "after-wait"]) {
    try {
      await capture(theme, moment);
    } catch (error) {
      check(`${theme}-${moment} completed`, false, error.message);
    }
  }
}
clearTimeout(watchdog);
save();
const failed = results.filter((result) => !result.ok).length;
console.log(`RESULT: chat-catchup ${side} ${failed ? `failed (${failed} checks)` : "passed"}`);
process.exitCode = failed ? 1 : 0;
