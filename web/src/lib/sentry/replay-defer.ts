// The session replay's recorder, out of the way of the frame it records (lib/sentry/sentry-replay.ts, #39011). As the SDK
// has it, the recorder works through each batch of DOM changes at once, in the microtask after them: a switch to a long
// chat waited for thousands of new nodes to be written down before it was painted. Here the batches wait for the
// browser's next idle moment, at most WAIT_MS, and go to the recorder as one. It reads the nodes as they are then, with
// its own masking, so what it writes down is the page as it came to be, never more of it.
//
// What happens on the page keeps its order:
//  - the recorder's own listeners for what follows a change by itself (a scroll, a focus move, the selection, media)
//    wait behind the changes that came before them: those are mostly about elements the recorder has not written down
//    yet, and an event on an unknown element is lost to the replay;
//  - a click, a tap or an input first sends the changes waiting, at once; so does the page being hidden or left.
//
// It reaches the recorder through the SDK's replay container: `startRecording` runs with an observer and with
// document.addEventListener of ours, for that one synchronous call, so nobody else's observer or listener is touched. A
// container without that method records as the SDK has it (sentry-replay.recorder.test.ts fails then).

/** The longest a change waits. */
export const WAIT_MS = 1_000;
/** The most changes kept waiting: the SDK ends a replay for good over 10,000 in one batch (its `mutationLimit`). */
export const MOST_WAITING = 5_000;

/** The recorder's listeners on the document that wait with the changes: each writes down which element it is about. */
const WAIT_TOO = new Set(["scroll", "focus", "blur", "selectionchange", "play", "pause", "seeked", "volumechange", "ratechange"]);
/** What a person does: the changes before it go first. */
const PERSON = ["pointerdown", "pointerup", "click", "dblclick", "contextmenu", "touchstart", "touchend", "touchcancel", "input", "change"];

/** The part of the SDK's replay container used here. */
export interface Recorder {
  startRecording(): void;
}

type Win = Window & typeof globalThis;

/** Lets `recorder` work after the frame from its next start on; returns how to undo it. Without a recorder to reach,
 *  nothing changes and it returns null. */
export function recordAfterFrame(recorder: Partial<Recorder> | undefined, win: Win = window): (() => void) | null {
  const own = recorder?.startRecording;
  if (!recorder || typeof own !== "function") return null;
  const doc = win.document;
  const Native = win.MutationObserver;
  const idle = typeof win.requestIdleCallback === "function"
    ? (fn: () => void) => void win.requestIdleCallback(fn, { timeout: WAIT_MS })
    : (fn: () => void) => void win.setTimeout(fn, 50);
  let on = true;
  // in order: a batch of changes for its observer, or a listener's call
  let queue: (MutationRecord[] | (() => void))[] = [];
  let changes = 0;
  let asked = false;
  let current: RecorderObserver | null = null;

  const flush = () => {
    while (queue.length) {
      const batch: MutationRecord[] = [];
      while (Array.isArray(queue[0])) for (const m of queue.shift() as MutationRecord[]) batch.push(m);
      if (batch.length) {
        changes = 0;
        current?.hand(batch);
      }
      while (typeof queue[0] === "function") (queue.shift() as () => void)();
    }
  };
  const later = () => {
    if (asked) return;
    asked = true;
    idle(() => {
      asked = false;
      flush();
    });
  };

  /** The recorder's observer of the page's document; of anything else (a shadow root) the browser's own. */
  class RecorderObserver extends Native {
    private deferred = false;
    private listeners: (() => void)[] = [];
    constructor(private readonly deliver: MutationCallback) {
      super((records, observer) => (observer as RecorderObserver).got(records));
    }
    private got(records: MutationRecord[]) {
      if (!this.deferred || !on || doc.visibilityState === "hidden") {
        flush();
        return this.hand(records);
      }
      // never more in one batch than the page itself made, once over the limit
      if (changes + records.length > MOST_WAITING) flush();
      if (records.length > MOST_WAITING) return this.hand(records);
      queue.push(records);
      changes += records.length;
      later();
    }
    hand(records: MutationRecord[]) {
      this.deliver(records, this);
    }
    override observe(target: Node, options?: MutationObserverInit) {
      if (target === doc) {
        this.deferred = true;
        this.listeners = taken.splice(0);
        current = this;
      }
      super.observe(target, options);
    }
    override takeRecords() {
      if (current !== this) return super.takeRecords();
      const waiting = queue.filter((x) => Array.isArray(x)).flat() as MutationRecord[];
      queue = [];
      changes = 0;
      return [...waiting, ...super.takeRecords()];
    }
    override disconnect() {
      super.disconnect();
      for (const off of this.listeners.splice(0)) off();
      if (current === this) current = null;
    }
  }

  // the listeners the recorder adds while it starts, taken over by the observer it starts with
  const taken: (() => void)[] = [];
  const listen = doc.addEventListener;
  const recorderListens = function (this: Document, type: string, fn: EventListenerOrEventListenerObject | null, options?: boolean | AddEventListenerOptions) {
    if (!WAIT_TOO.has(type) || typeof fn !== "function") return listen.call(doc, type, fn as EventListener, options);
    const waits = (e: Event) => {
      if (on && queue.length) queue.push(() => fn(e));
      else fn(e);
    };
    listen.call(doc, type, waits, options);
    const off = () => doc.removeEventListener(type, waits, options);
    if (current) current["listeners"].push(off);
    else taken.push(off);
  };

  const start = () => {
    const had = Object.getOwnPropertyDescriptor(doc, "addEventListener");
    win.MutationObserver = RecorderObserver;
    doc.addEventListener = recorderListens as Document["addEventListener"];
    try {
      own.call(recorder);
    } finally {
      win.MutationObserver = Native;
      if (had) Object.defineProperty(doc, "addEventListener", had);
      else delete (doc as Partial<Document>).addEventListener;
    }
  };
  recorder.startRecording = start;

  const hide = () => {
    if (doc.visibilityState === "hidden") flush();
  };
  const CAPTURE = { capture: true, passive: true };
  for (const type of PERSON) win.addEventListener(type, flush, CAPTURE);
  win.addEventListener("visibilitychange", hide, CAPTURE);
  win.addEventListener("pagehide", flush, CAPTURE);
  return () => {
    flush();
    on = false;
    if (recorder.startRecording === start) delete recorder.startRecording;
    for (const type of PERSON) win.removeEventListener(type, flush, CAPTURE);
    win.removeEventListener("visibilitychange", hide, CAPTURE);
    win.removeEventListener("pagehide", flush, CAPTURE);
  };
}
