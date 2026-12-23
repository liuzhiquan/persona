// @vitest-environment jsdom
// The recorder after the frame (replay-defer.ts) with the SDK's own replay, not a stand-in: when an SDK upgrade no
// longer lets it in, the first test fails (and the page records as the SDK has it). The rest records the same steps both
// ways and compares what is kept.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MOST_WAITING, recordAfterFrame, type Recorder } from "./replay-defer";

type Ev = { type: number; timestamp: number; data: Record<string, unknown> };
type Node0 = { id: number; type: number; tagName?: string; textContent?: string; attributes?: Record<string, unknown>; childNodes?: Node0[]; isStyle?: boolean };

let idles: (() => void)[] = [];
let visibility: DocumentVisibilityState = "visible";
const idle = () => { for (const fn of idles.splice(0)) fn(); };
const tick = () => new Promise<void>((r) => setTimeout(r, 0));

beforeEach(() => {
  vi.resetModules();
  idles = [];
  visibility = "visible";
  document.body.innerHTML = `<main id="page"><p>first words</p></main>`;
  vi.stubGlobal("requestIdleCallback", (fn: () => void) => idles.push(fn));
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => visibility });
  // the SDK records in a browser only, and tells jsdom's Node from one by the process
  Object.defineProperty(process, "type", { configurable: true, value: "renderer" });
});
afterEach(() => {
  finish();
  Reflect.deleteProperty(process, "type");
  Reflect.deleteProperty(document, "visibilityState");
  vi.unstubAllGlobals();
});
let finish = () => {};

/** The page recorded by addReplay; `deferred: false` as the SDK has it. */
async function record(deferred = true) {
  if (!deferred) vi.doMock("./replay-defer", () => ({ recordAfterFrame: () => null }));
  const sdk = await import("@sentry/react");
  const { addReplay } = await import("./sentry-replay");
  const client = sdk.init({ dsn: "https://key@errors.example.com/1", defaultIntegrations: false, integrations: [], replaysSessionSampleRate: 1, transport: () => ({ send: async () => ({}), flush: async () => true }) })!;
  const seen: Ev[] = [];
  let container: (Recorder & { addUpdate(fn: () => unknown): void; pause(): void; resume(): void; eventBuffer: { addEvent(e: Ev): Promise<void> } }) | undefined;
  const stop = addReplay({ origin: "https://hub.example.com", base: "", page: () => "assistant", pathPattern: (p: string) => p, scrubText: (t: string) => t } as never);
  const replay = client.getIntegrationByName("Replay") as unknown as { _replay: typeof container; _isInitialized: boolean };
  finish = () => {
    finish = () => {};
    stop();
    replay._isInitialized = false; // the SDK allows one a page; each test is a page
    vi.doUnmock("./replay-defer");
    vi.resetModules();
  };
  container = replay._replay;
  const buffer = container!.eventBuffer;
  const add = buffer.addEvent.bind(buffer);
  buffer.addEvent = (e) => (seen.push(structuredClone(e)), add(e));
  return { seen, container: container!, mutations: () => seen.filter((e) => e.type === 3 && e.data.source === 0) };
}
const at = (seen: Ev[], source: number) => seen.filter((e) => e.type === 3 && e.data.source === source);
/** Every value recorded, wherever it was written down (a masked input's as the element's or as the event's). A covered
 *  element's box names nothing but its own class, which is left out. */
const texts = (events: Ev[]) => {
  const out: string[] = [];
  const walk = (n?: Node0) => {
    if (!n) return;
    if (typeof n.textContent === "string" && !n.isStyle) out.push(n.textContent);
    for (const [k, v] of Object.entries(n.attributes ?? {})) if (typeof v === "string" && !(k === "class" && "rr_width" in n.attributes!)) out.push(v);
    n.childNodes?.forEach(walk);
  };
  for (const e of events) {
    walk(e.data.node as Node0 | undefined);
    if (typeof e.data.text === "string") out.push(e.data.text);
    for (const a of (e.data.adds as { node: Node0 }[] | undefined) ?? []) walk(a.node);
    for (const t of (e.data.texts as { value: string }[] | undefined) ?? []) out.push(t.value);
    for (const a of (e.data.attributes as { attributes: Record<string, unknown> }[] | undefined) ?? []) for (const [k, v] of Object.entries(a.attributes)) if (typeof v === "string" && k !== "rr_width") out.push(v);
  }
  return out;
};
const row = (text: string, attrs: Record<string, string> = {}) => {
  const el = document.createElement("p");
  el.textContent = text;
  for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
  return el;
};

describe("the recorder after the frame", () => {
  it("reaches the SDK's recorder: changes wait for an idle moment, from the first start and after a pause", async () => {
    const r = await record();
    const page = document.getElementById("page")!;
    page.append(row("one"));
    await tick();
    page.append(row("two"));
    await tick();
    expect(r.mutations(), "the SDK let its recorder's observer go: see replay-defer.ts").toHaveLength(0);
    idle();
    await tick();
    expect(r.mutations()).toHaveLength(1); // both, as one
    expect((r.mutations()[0].data.adds as unknown[]).length).toBe(4);

    r.container.pause(); // five idle minutes: the SDK stops the recorder and starts it again at the next activity
    r.container.resume();
    page.append(row("three"));
    await tick();
    const before = r.mutations().length;
    idle();
    await tick();
    expect(r.mutations().length).toBe(before + 1);
  });

  it("records as the SDK has it when the recorder cannot be reached", async () => {
    expect(recordAfterFrame(undefined)).toBeNull();
    expect(recordAfterFrame({})).toBeNull();
    const r = await record(false);
    document.getElementById("page")!.append(row("one"));
    await tick();
    expect(r.mutations()).toHaveLength(1);
  });

  it("leaves everybody else's observers and listeners alone", async () => {
    const Native = window.MutationObserver;
    const listen = document.addEventListener;
    const early: number[] = [];
    const other = new MutationObserver((m) => early.push(m.length));
    other.observe(document, { childList: true, subtree: true, attributes: true, characterData: true, attributeOldValue: true, characterDataOldValue: true });
    const r = await record();
    expect(window.MutationObserver).toBe(Native);
    expect(document.addEventListener).toBe(listen);
    expect(Object.hasOwn(document, "addEventListener")).toBe(false);
    const late: number[] = [];
    const after = new MutationObserver((m) => late.push(m.length));
    after.observe(document, { childList: true, subtree: true });
    const scrolls: string[] = [];
    document.addEventListener("scroll", () => scrolls.push("other"), true);
    document.getElementById("page")!.append(row("one"));
    await tick();
    document.getElementById("page")!.dispatchEvent(new Event("scroll"));
    expect([early.length, late.length, scrolls.length, r.mutations().length]).toEqual([1, 1, 1, 0]);
    r.container.pause();
    expect(window.MutationObserver).toBe(Native);
    other.disconnect();
    after.disconnect();
  });

  it("sends what waits as the page is hidden or left, and waits for nothing while it is hidden", async () => {
    const r = await record();
    const page = document.getElementById("page")!;
    page.append(row("one"));
    await tick();
    visibility = "hidden";
    document.dispatchEvent(new Event("visibilitychange", { bubbles: true }));
    expect(r.mutations()).toHaveLength(1);
    page.append(row("two"));
    await tick();
    expect(r.mutations()).toHaveLength(2);
    visibility = "visible";
    page.append(row("three"));
    await tick();
    expect(r.mutations()).toHaveLength(2);
    window.dispatchEvent(new Event("pagehide"));
    expect(r.mutations()).toHaveLength(3);
  });

  it("never hands over a batch the SDK would end the replay for, when the page itself made none", async () => {
    const r = await record();
    const page = document.getElementById("page")!;
    for (let batch = 0; batch < 6; batch++) {
      for (let i = 0; i < MOST_WAITING / 2 - 10; i++) page.setAttribute("data-n", `${batch}-${i}`);
      await tick();
    }
    idle();
    await tick();
    expect(r.mutations().length).toBeGreaterThan(1);
    page.append(row("still recording"));
    await tick();
    const before = r.mutations().length;
    idle();
    await tick();
    expect(r.mutations().length).toBe(before + 1);
  }, 20_000);

  it("sends the changes before a click, a tap or an input ahead of it", async () => {
    const r = await record();
    const page = document.getElementById("page")!;
    const button = document.createElement("button");
    page.append(button);
    await tick();
    button.dispatchEvent(new MouseEvent("click", { bubbles: true, clientX: 1, clientY: 2 }));
    await tick();
    expect(r.mutations()).toHaveLength(1);
    const click = at(r.seen, 2).find((e) => e.data.type === 2)!;
    expect(click.data.id).not.toBe(-1);
    expect(r.seen.indexOf(r.mutations()[0])).toBeLessThan(r.seen.indexOf(click));
  });
});

/** The same steps on the page, each followed by a turn of the event loop. */
async function steps(step: () => Promise<void>) {
  const page = document.getElementById("page")!;
  const secret = row("SECRET words", { title: "SECRET title" });
  page.append(secret);
  await step();
  secret.className = "sentry-block"; // covered while its changes wait
  await step();
  const swapped = row("SWAPPED before");
  page.append(swapped);
  await step();
  swapped.textContent = "after"; // replaced while its first text waits
  await step();
  const gone = row("GONE at once", { "aria-label": "GONE label" });
  page.append(gone);
  await step();
  gone.remove();
  const box = document.createElement("textarea");
  const scroller = document.createElement("div");
  scroller.append(row("a line"));
  const video = document.createElement("audio");
  page.append(box, scroller, video);
  await step();
  box.focus();
  scroller.scrollTop = 40;
  scroller.dispatchEvent(new Event("scroll"));
  box.value = "TYPED";
  box.dispatchEvent(new Event("input", { bubbles: true }));
  await step();
  const range = document.createRange();
  range.selectNodeContents(scroller);
  document.getSelection()!.removeAllRanges();
  document.getSelection()!.addRange(range);
  document.dispatchEvent(new Event("selectionchange"));
  page.append(row("more"));
  await step();
  scroller.dispatchEvent(new MouseEvent("click", { bubbles: true }));
  await step();
}

describe("the same steps recorded both ways", () => {
  /** Each event about an element, by what it is about in the recording rebuilt up to it. */
  const about = (seen: Ev[]) => {
    const known = new Map<number, Node0>();
    const learn = (n: Node0) => { known.set(n.id, n); n.childNodes?.forEach(learn); };
    const out: string[] = [];
    let unknown = 0;
    for (const e of seen) {
      if (e.type === 2) learn(e.data.node as Node0);
      if (e.type !== 3) continue;
      if (e.data.source === 0) { for (const a of e.data.adds as { node: Node0 }[]) learn(a.node); continue; }
      const ids = [e.data.id, ...((e.data.ranges as { start: number; end: number }[] | undefined) ?? []).flatMap((r) => [r.start, r.end])].filter((id) => typeof id === "number") as number[];
      for (const id of ids) {
        const n = known.get(id);
        if (!n) unknown++;
        out.push(`${e.data.source}/${String(e.data.type ?? "")} ${n ? (n.tagName ?? "text") : "unknown"}`);
      }
    }
    return { out: out.sort(), unknown };
  };

  it("keeps no word more than before, and points every kind of event at the same element", async () => {
    const plain = await record(false);
    await steps(tick);
    const now = plain.seen.slice();
    finish();
    document.body.innerHTML = `<main id="page"><p>first words</p></main>`;
    const r = await record();
    await steps(tick);
    idle();
    await tick();
    const later = r.seen.slice();

    const had = new Set(texts(now));
    expect(texts(later).filter((t) => !had.has(t))).toEqual([]);
    for (const word of ["SECRET", "SWAPPED", "GONE", "TYPED", "words"]) expect(JSON.stringify(later)).not.toContain(word);

    const a = about(now), b = about(later);
    expect(b.unknown).toBeLessThanOrEqual(a.unknown);
    expect(new Set(b.out)).toEqual(new Set(a.out));
    for (const source of [2, 3, 5]) expect(at(later, source).length, `events of source ${source}`).toBe(at(now, source).length);
  });
});
