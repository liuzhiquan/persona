import { describe, expect, it } from "vitest";
import { taskConversationFilterEnabled } from "./conversation-filter";

describe("taskConversationFilterEnabled", () => {
  const features = ["tasks_conversation_filter_v1"];
  it("prefers the target manager's own roster flag in a mixed fleet", () => {
    expect(taskConversationFilterEnabled([], true, true)).toBe(true);
    // Online row without the capability: omission is authoritative, even under the aggregate hello flag.
    expect(taskConversationFilterEnabled(features, true, undefined)).toBe(false);
    expect(taskConversationFilterEnabled([], true, false)).toBe(false);
  });
  it("falls back to the aggregate feature while the row is unknown or offline", () => {
    expect(taskConversationFilterEnabled(features, undefined, undefined)).toBe(true);
    expect(taskConversationFilterEnabled(features, false, undefined)).toBe(true);
    expect(taskConversationFilterEnabled([], undefined, undefined)).toBe(false);
  });
});
