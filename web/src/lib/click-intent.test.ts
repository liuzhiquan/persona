import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { clickIntent, DOUBLE_PRESS_MS } from "./click-intent";

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

describe("clickIntent", () => {
  it("fires the single press only after the window passes", () => {
    const single = vi.fn();
    const double = vi.fn();
    const c = clickIntent(single, double);
    c.press();
    vi.advanceTimersByTime(DOUBLE_PRESS_MS - 1);
    expect(single).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(single).toHaveBeenCalledTimes(1);
    expect(double).not.toHaveBeenCalled();
  });

  it("turns two presses within the window into one double and no single", () => {
    const single = vi.fn();
    const double = vi.fn();
    const c = clickIntent(single, double);
    c.press();
    vi.advanceTimersByTime(100);
    c.press();
    vi.advanceTimersByTime(DOUBLE_PRESS_MS * 2);
    expect(double).toHaveBeenCalledTimes(1);
    expect(single).not.toHaveBeenCalled();
  });

  it("treats two slow presses as two singles, and cancel drops a pending one", () => {
    const single = vi.fn();
    const c = clickIntent(single, vi.fn());
    c.press();
    vi.advanceTimersByTime(DOUBLE_PRESS_MS);
    c.press();
    vi.advanceTimersByTime(DOUBLE_PRESS_MS);
    expect(single).toHaveBeenCalledTimes(2);
    c.press();
    c.cancel();
    vi.advanceTimersByTime(DOUBLE_PRESS_MS);
    expect(single).toHaveBeenCalledTimes(2);
  });
});
