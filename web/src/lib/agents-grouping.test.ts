import { afterEach, describe, expect, it, vi } from "vitest";
import { highlightsEnabled, markHighlightsUnsupported, resetHighlightsUnsupportedForTest } from "./agents-grouping";
import { shownGrouping } from "./sidebar-api";
import { refreshAssistant, reset } from "./store";

describe("the grouping shown (#38983)", () => {
  const at = (p: Partial<Parameters<typeof shownGrouping>[0]>) => shownGrouping({ hub: "machine", local: "highlights", previous: "space", highlights: true, workspaceTree: false, ...p });

  it("keeps Highlights, chosen here, whatever the hub shares", () => {
    for (const hub of ["machine", "state", "recent", undefined]) expect(at({ hub }).grouping).toBe("highlights");
  });
  it("goes to the hub's grouping without Highlights, else to the last ordinary one chosen here", () => {
    expect(at({ highlights: false })).toEqual({ grouping: "machine", ordinary: "machine" });
    expect(at({ highlights: false, hub: undefined })).toEqual({ grouping: "space", ordinary: "space" });
    expect(at({ highlights: false, hub: undefined, previous: null }).grouping).toBe("todo");
    expect(at({}).ordinary).toBe("machine");
  });
  it("is the hub's over an ordinary one chosen here, unless this browser does not offer the hub's", () => {
    expect(at({ local: "state" }).grouping).toBe("machine");
    expect(at({ local: "state", hub: "recent" }).grouping).toBe("state");
    expect(at({ local: null, hub: undefined }).grouping).toBe("todo");
    // the hub has no word for Highlights; if it ever sent one, it would not turn it on here
    expect(at({ local: "state", hub: "highlights" }).grouping).toBe("state");
  });
  it("is By repository while a workspace is opened in its tree, over the hub's, Highlights and one chosen here (#39064)", () => {
    for (const p of [{}, { hub: undefined }, { local: "state" }, { local: null, hub: undefined }, { highlights: false }]) {
      expect(at({ ...p, workspaceTree: true })).toEqual({ grouping: "repo", ordinary: "repo" });
    }
  });
});

describe("whether Highlights is offered", () => {
  afterEach(() => { resetHighlightsUnsupportedForTest(); reset(); vi.unstubAllGlobals(); });
  it("is while Labs has it on, until the hub answers 404", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => Response.json({ manager: "assistant", agents_highlights: true, conversations: [] })));
    expect(highlightsEnabled()).toBe(false);
    await refreshAssistant();
    expect(highlightsEnabled()).toBe(true);
    markHighlightsUnsupported();
    expect(highlightsEnabled()).toBe(false);
  });
});
