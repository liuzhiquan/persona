// Tells a single press from a double press on one control (the outline's ✓: one press marks read, two clear). The
// first press waits `delayMs`; a second within it cancels the single and fires the double, so a row the single would
// move away (the Unread tab) stays put long enough for the double to land.
export const DOUBLE_PRESS_MS = 220;

export interface ClickIntent {
  /** Feed every press of the control. */
  press: () => void;
  /** Drops a pending single press (the control unmounted). */
  cancel: () => void;
}

export function clickIntent(onSingle: () => void, onDouble: () => void, delayMs = DOUBLE_PRESS_MS,
  timers: { set: (fn: () => void, ms: number) => unknown; clear: (handle: unknown) => void } = {
    set: (fn, ms) => setTimeout(fn, ms),
    clear: (h) => clearTimeout(h as ReturnType<typeof setTimeout>),
  }): ClickIntent {
  let pending: unknown = null;
  return {
    press() {
      if (pending !== null) {
        timers.clear(pending);
        pending = null;
        onDouble();
        return;
      }
      pending = timers.set(() => {
        pending = null;
        onSingle();
      }, delayMs);
    },
    cancel() {
      if (pending !== null) timers.clear(pending);
      pending = null;
    },
  };
}
