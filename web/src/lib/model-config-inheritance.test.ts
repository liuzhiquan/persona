import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import type { ModelConfigurationBody, ModelPurposeBody } from "./model-config";
import type { ModelInheritanceCatalog } from "./model-inheritance-wire";
import { agentsOverride, buildInheritanceView, catalogLists, followedCategory, larkAgentOverride, purposeLaunch, withPurposeAfter, withUsesAfterCategories } from "./model-config-execution";

const fixture = JSON.parse(readFileSync(new URL("../../../spec/fixtures/model-inheritance/catalogs.json", import.meta.url), "utf8")) as {
  legacy: ModelConfigurationBody;
  inheritance: ModelConfigurationBody & Required<Pick<ModelInheritanceCatalog, "layout_version" | "overrides_revision" | "counts">>;
  detail: ModelPurposeBody;
};

describe("model catalog rolling compatibility", () => {
  it("keeps the ordinary catalog usable by the original selectors", () => {
    const { legacy, inheritance, detail } = fixture;
    const categories = ["assistant", "agent.new", "kb", "inbox.triage", "agent.delegate", "translate"];
    expect(legacy.purposes.slice(0, 6).map((p) => p.id)).toEqual(categories);
    expect(legacy.purposes.slice(0, 6).every((p) => p.uses?.length && p.category_id === p.id && !("parent" in p))).toBe(true);
    expect(inheritance.purposes.slice(0, legacy.purposes.length).map(({ inheritance: _, ...row }) => row)).toEqual(legacy.purposes);
    const arranged = withUsesAfterCategories(withPurposeAfter(legacy, "assistant.supervise", "assistant"));
    expect(catalogLists(legacy, "assistant.supervise")).toBe(true);
    expect(arranged.purposes.filter((p) => p.id === "assistant.supervise")).toHaveLength(1);
    const byID = new Map(arranged.purposes.map((purpose) => [purpose.id, purpose]));
    expect(agentsOverride(byID.get("inbox.agent")!)).toBe(true);
    expect(larkAgentOverride(byID.get("lark.agent")!)).toBe(true);
    expect(followedCategory(byID.get("meeting.minutes")!, arranged.purposes)?.id).toBe("kb");
    expect(followedCategory(byID.get("translate")!, arranged.purposes)).toBeUndefined();
    expect(detail.purpose.category_id).toBe("inbox.triage");
    expect(detail.purpose.fields).toEqual([]);
  });

  it("announces the new layout while an old Manager is identifiable by omission", () => {
    const { legacy, inheritance } = fixture;
    expect(legacy.layout_version).toBeUndefined();
    expect(legacy.purposes.every((p) => p.inheritance === undefined)).toBe(true);
    expect(inheritance.layout_version).toBe(1);
    expect(inheritance.counts).toEqual({ total: 11, by_root: { assistant: 5, "agent.new": 1, kb: 5 }, plugins: 1 });
    const byID = new Map(inheritance.purposes.map((p) => [p.id, p.inheritance]));
    expect(byID.get("translate")?.reset).toMatchObject({
      target_id: "inbox.triage", effective_resolved: { model: "claude-haiku-custom" }, compatible: true,
    });
    expect(byID.get("meeting.room")?.reset?.compatible).toBe(false);
    expect(byID.get("inbox.agent")?.reset?.compatible).toBeNull();
    expect(byID.get("task.morning")?.parent_id).toBe("schedule.default");
    expect(byID.get("task.morning")?.reset?.target_id).toBe("schedule.default");
  });

  it("exposes schedule.default and health.workout only in the inheritance catalog under assistant", () => {
    const { legacy, inheritance } = fixture;
    for (const id of ["schedule.default", "health.workout"]) {
      expect(legacy.purposes.some((p) => p.id === id)).toBe(false);
      const row = inheritance.purposes.find((p) => p.id === id);
      expect(row).toBeDefined();
      expect(row?.category_id).toBe("assistant");
      expect(row?.parent).toBe("assistant");
      expect(row?.kind).toBe("launcher");
      expect(row?.launch).toBe("headless");
      expect(purposeLaunch({ ...row!, launch: undefined })).toBe("headless");
      expect(row?.fields).toContain("provider");
      expect(row?.fields).toContain("model");
      expect(row?.inheritance).toMatchObject({ kind: "child", root_id: "assistant", parent_id: "assistant", model_state: "inherited" });
    }
    const view = buildInheritanceView(inheritance, "");
    const assistant = view?.roots.find((r) => r.rootId === "assistant");
    expect(assistant?.children.map((p) => p.id)).toEqual([
      "assistant.main", "assistant.supervise", "meeting.room", "lark.agent", "larkx.guest", "owner_words.progress",
      "schedule.default", "health.workout", "task.morning",
    ]);
  });
});
