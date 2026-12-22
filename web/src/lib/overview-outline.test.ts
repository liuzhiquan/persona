import { afterEach, describe, expect, it, vi } from "vitest";

const apiMock = vi.hoisted(() => vi.fn());
vi.mock("./api", () => ({ api: apiMock }));
const chosen = vi.hoisted(() => ({ id: null as string | null }));
vi.mock("./manager-choice", () => ({
  chosenManager: () => chosen.id,
  stampedHeaders: (m: string | undefined) => (m ? { "X-Persona-Manager": m } : undefined),
}));

import {
  outlineClient,
  outlineLeaves,
  outlineQuery,
  outlineStamp,
  outlineTarget,
  parseOutlineAnswer,
  parseOutlineNode,
  parseOutlinePromptConfig,
  parseOutlineTime,
  patchOutlineNode,
  withoutOutlineNodes,
} from "./overview-outline";

afterEach(() => {
  apiMock.mockReset();
  chosen.id = null;
});

const leaf = { id: "n1", direction_id: "d1", kind: "question", source_kind: "chat", title: "A", status: "concluded", revision: 2, read: false, user_added: false, user_locked: false };

describe("parsing", () => {
  it("treats a missing, null, empty or zero time as unset", () => {
    expect(parseOutlineTime(undefined)).toBeNull();
    expect(parseOutlineTime(null)).toBeNull();
    expect(parseOutlineTime("")).toBeNull();
    expect(parseOutlineTime("0001-01-01T00:00:00Z")).toBeNull();
    expect(parseOutlineTime("garbage")).toBeNull();
    expect(parseOutlineTime("2026-12-22T03:04:05Z")).toBe("2026-12-22T03:04:05Z");
  });

  it("reads a node whatever form its optional timestamps take", () => {
    for (const v of [undefined, null, ""]) {
      const n = parseOutlineNode({ ...leaf, acked_at: v, cleared_at: v, updated_at: v });
      expect(n.ackedAt).toBeNull();
      expect(n.clearedAt).toBeNull();
      expect(n.updatedAt).toBeNull();
    }
    const n = parseOutlineNode({ ...leaf, source_kind: "task", acked_at: "2026-12-22T01:00:00Z", children: [leaf] });
    expect(n.sourceKind).toBe("task");
    expect(n.ackedAt).toBe("2026-12-22T01:00:00Z");
    expect(n.children).toHaveLength(1);
  });

  it("falls back to safe values for unknown vocabulary", () => {
    const n = parseOutlineNode({ kind: "nope", status: "nope", source_kind: "nope" });
    expect([n.kind, n.status, n.sourceKind]).toEqual(["question", "concluded", "chat"]);
  });

  it("reads an answer with counts and sections", () => {
    const a = parseOutlineAnswer({ group_by: "day", view: "unread", today: "2026-12-22", direction_id: "", sections: [{ key: "today", nodes: [leaf] }], counts: { all: 3, unread: 1, read: 1, active_blocked: 1, cleared: 4 } });
    expect(a.groupBy).toBe("day");
    expect(a.view).toBe("unread");
    expect(a.directionId).toBe("");
    expect(a.sections[0].nodes[0].id).toBe("n1");
    expect(a.counts.cleared).toBe(4);
    expect(parseOutlineAnswer(null).sections).toEqual([]);
  });

  it("reads a prompt configuration", () => {
    const p = parseOutlinePromptConfig({ scope: "d1", custom_instructions: "x", inherited: true, inherited_from: "global", updated_at: null });
    expect(p).toMatchObject({ scope: "d1", customInstructions: "x", requireExplicitSubject: true, inherited: true, inheritedFrom: "global", updatedAt: null });
  });
});

describe("client", () => {
  it("lists with the direction, grouping, view and zone", async () => {
    apiMock.mockResolvedValue({ sections: [] });
    await outlineClient.list({ direction: "", groupBy: "day", view: "cleared", tz: "UTC" });
    expect(apiMock).toHaveBeenCalledWith("/assistant/overview-outline", expect.objectContaining({ query: { direction_id: "", group_by: "day", view: "cleared", tz: "UTC" } }));
    expect(outlineQuery({ tz: "" })).toEqual({});
  });

  it("moves a node with parent_id, move_to_root, sort_order and kind, and sends only what is set", async () => {
    apiMock.mockResolvedValue({ id: "x" });
    await outlineClient.edit("x", { parentId: "g2", sortOrder: 1536.7, kind: "subgroup" });
    await outlineClient.edit("x", { moveToRoot: true, sortOrder: -1024 });
    await outlineClient.edit("x", { sortOrder: 0 });
    expect(apiMock.mock.calls.map(([, init]) => init.json)).toEqual([
      { parent_id: "g2", sort_order: 1536, kind: "subgroup" },
      { move_to_root: true, sort_order: -1024 },
      { sort_order: 0 },
    ]);
  });

  it("calls every write route with its method", async () => {
    apiMock.mockResolvedValue({ changed: 1, cleared: 2 });
    await outlineClient.ack("a/b", true);
    await outlineClient.ack("x", false);
    await outlineClient.clear("x");
    await outlineClient.restore("x");
    await outlineClient.edit("x", { title: "T" });
    expect(await outlineClient.clearRead("")).toBe(2);
    await outlineClient.clearRead();
    const calls = apiMock.mock.calls.map(([path, init]) => `${init.method} ${path}`);
    expect(calls).toEqual([
      "POST /assistant/overview-outline/nodes/a%2Fb/ack",
      "DELETE /assistant/overview-outline/nodes/x/ack",
      "POST /assistant/overview-outline/nodes/x/clear",
      "POST /assistant/overview-outline/nodes/x/restore",
      "PATCH /assistant/overview-outline/nodes/x",
      "POST /assistant/overview-outline/clear-read",
      "POST /assistant/overview-outline/clear-read",
    ]);
    expect(apiMock.mock.calls[4][1].json).toEqual({ title: "T" });
    expect(apiMock.mock.calls[5][1].json).toEqual({ direction_id: "" });
    expect(apiMock.mock.calls[6][1].json).toEqual({});
  });

  it("adds a node with only the fields given", async () => {
    apiMock.mockResolvedValue(leaf);
    await outlineClient.add({ directionId: "d1", title: "T", groupTitle: " G ", sourceConversationId: "d1", sourceMessageAnchor: "segment:3" });
    expect(apiMock.mock.calls[0][0]).toBe("/assistant/overview-outline/nodes");
    expect(apiMock.mock.calls[0][1].json).toEqual({ direction_id: "d1", title: "T", group_title: "G", source_conversation_id: "d1", source_message_anchor: "segment:3" });
  });

  it("reads, saves and resets a prompt scope", async () => {
    apiMock.mockResolvedValue({ scope: "global" });
    await outlineClient.prompt("global");
    await outlineClient.putPrompt("d1", "rules", false);
    await outlineClient.resetPrompt("d1");
    expect(apiMock.mock.calls.map(([p, i]) => `${i.method ?? "GET"} ${p}`)).toEqual([
      "GET /assistant/overview-outline/prompt-config",
      "PUT /assistant/overview-outline/prompt-config",
      "DELETE /assistant/overview-outline/prompt-config",
    ]);
    expect(apiMock.mock.calls[1][1].json).toEqual({ scope: "d1", custom_instructions: "rules", require_explicit_subject: false });
    expect(apiMock.mock.calls[2][1].query).toEqual({ scope: "d1" });
  });
});

describe("manager scoping", () => {
  const managerOf = (i: number) => apiMock.mock.calls[i][1].headers?.["X-Persona-Manager"];

  it("names the shown manager on every route, over the switcher's pick", async () => {
    chosen.id = "picked";
    apiMock.mockResolvedValue({ changed: 1 });
    await outlineClient.list({ tz: "UTC" }, "m2");
    await outlineClient.add({ directionId: "d1", title: "T" }, "m2");
    await outlineClient.edit("x", { title: "T" }, "m2");
    await outlineClient.ack("x", true, "m2");
    await outlineClient.clear("x", "m2");
    await outlineClient.restore("x", "m2");
    await outlineClient.clearRead(undefined, "m2");
    await outlineClient.prompt("global", "m2");
    await outlineClient.putPrompt("global", "", true, "m2");
    await outlineClient.resetPrompt("global", "m2");
    expect(apiMock.mock.calls.map((_, i) => managerOf(i))).toEqual(Array(10).fill("m2"));
  });

  it("falls back to the switcher's pick, and sends none for the default", async () => {
    apiMock.mockResolvedValue({ sections: [] });
    await outlineClient.list({ tz: "UTC" });
    chosen.id = "picked";
    await outlineClient.list({ tz: "UTC" });
    expect([managerOf(0), managerOf(1)]).toEqual([undefined, "picked"]);
  });
});

describe("helpers", () => {
  const now = new Date(2026, 11, 22, 15, 0);
  it("stamps today as HH:MM and other days as MM-DD HH:MM", () => {
    expect(outlineStamp({ updatedAt: new Date(2026, 11, 22, 9, 5).toISOString(), activityDate: "" }, now)).toBe("09:05");
    expect(outlineStamp({ updatedAt: new Date(2026, 11, 21, 14, 35).toISOString(), activityDate: "" }, now)).toBe("12-21 14:35");
    expect(outlineStamp({ updatedAt: null, activityDate: "2026-12-20" }, now)).toBe("12-20");
    expect(outlineStamp({ updatedAt: null, activityDate: "" }, now)).toBe("");
  });

  it("targets the source conversation, falling back to the direction", () => {
    expect(outlineTarget({ sourceConversationId: "c", sourceMessageAnchor: "segment:1", directionId: "d" })).toEqual({ conversation: "c", at: "segment:1" });
    expect(outlineTarget({ sourceConversationId: "", sourceMessageAnchor: "", directionId: "d" })).toEqual({ conversation: "d", at: "" });
  });

  it("walks, patches and prunes a tree", () => {
    const tree = [parseOutlineNode({ id: "g", kind: "group", children: [leaf, { ...leaf, id: "n2" }] })];
    expect(outlineLeaves(tree).map((n) => n.id)).toEqual(["n1", "n2"]);
    expect(outlineLeaves(patchOutlineNode(tree, "n2", { read: true }))[1].read).toBe(true);
    const pruned = withoutOutlineNodes(tree, new Set(["n1"]));
    expect(outlineLeaves(pruned).map((n) => n.id)).toEqual(["n2"]);
    expect(pruned[0].id).toBe("g");
  });
});
