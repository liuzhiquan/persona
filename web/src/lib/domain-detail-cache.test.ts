import { beforeEach, describe, expect, it } from "vitest";
import {
  domainDetailGeneration,
  domainDetailGenerationCurrent,
  domainDetailOwnerCache,
  invalidateDomainDetailCache,
  resetDomainDetailCache,
} from "./domain-detail-cache";
import type { Todo } from "./todos";

const todo = (id: string): Todo => ({ id } as Todo);

describe("domain detail cache invalidation (#38691 P2)", () => {
  beforeEach(() => resetDomainDetailCache());

  it("drops only the written id across every owner partition", () => {
    domainDetailOwnerCache("owner-a").set("t1", { updatedAt: "u1", at: 1, todo: todo("t1") });
    domainDetailOwnerCache("owner-a").set("t2", { updatedAt: "u1", at: 1, todo: todo("t2") });
    domainDetailOwnerCache("owner-b").set("t1", { updatedAt: "u1", at: 1, todo: todo("t1") });

    invalidateDomainDetailCache("t1");

    expect(domainDetailOwnerCache("owner-a").has("t1")).toBe(false);
    expect(domainDetailOwnerCache("owner-a").has("t2")).toBe(true);
    // A write is credential-scoped but the id may be cached under another partition after a login switch.
    expect(domainDetailOwnerCache("owner-b").has("t1")).toBe(false);
  });

  it("clears every owner partition when no id is given (push/external change)", () => {
    domainDetailOwnerCache("owner-a").set("t1", { updatedAt: "u1", at: 1, todo: todo("t1") });
    domainDetailOwnerCache("owner-b").set("t2", { updatedAt: "u1", at: 1, todo: todo("t2") });

    invalidateDomainDetailCache();

    expect(domainDetailOwnerCache("owner-a").size).toBe(0);
    expect(domainDetailOwnerCache("owner-b").size).toBe(0);
  });

  it("generation guard rejects a stale in-flight detail write after invalidation", () => {
    const generation = domainDetailGeneration("t1");
    expect(domainDetailGenerationCurrent("t1", generation)).toBe(true);

    invalidateDomainDetailCache("t1");

    expect(domainDetailGenerationCurrent("t1", generation)).toBe(false);
    // A read captured after the invalidation starts from the new generation and may cache again.
    const next = domainDetailGeneration("t1");
    expect(domainDetailGenerationCurrent("t1", next)).toBe(true);
  });

  it("a full invalidation also invalidates generations captured before it", () => {
    const generation = domainDetailGeneration("t1");
    invalidateDomainDetailCache();
    expect(domainDetailGenerationCurrent("t1", generation)).toBe(false);
  });
});
