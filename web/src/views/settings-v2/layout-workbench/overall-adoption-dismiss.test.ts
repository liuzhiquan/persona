// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { uIPlacementManagerID, uIPlacementScope } from "../../../lib/ui-placements-wire";
import {
  dismissRecommendationDigest,
  getDismissedRecommendationDigest,
  isRecommendationDigestDismissed,
  OVERALL_ADOPTION_DISMISS_STORAGE_KEY,
} from "./overall-adoption-dismiss";

describe("overall-adoption-dismiss local persistence (#38412)", () => {
  const ownerA = { hub_scope: "hub-a", manager_id: uIPlacementManagerID("m-1") };
  const ownerB = { hub_scope: "hub-b", manager_id: uIPlacementManagerID("m-1") };
  const ownerA2 = { hub_scope: "hub-a", manager_id: uIPlacementManagerID("m-2") };
  const regular = uIPlacementScope("web:regular");
  const compact = uIPlacementScope("web:compact");

  beforeEach(() => {
    localStorage.clear();
  });

  afterEach(() => {
    localStorage.clear();
  });

  it("keys dismissal strictly by (hubScope, ownerManagerId, scope, digest) and resurfaces on new digest", () => {
    expect(isRecommendationDigestDismissed(ownerA, regular, "digest-1")).toBe(false);
    expect(localStorage.getItem(OVERALL_ADOPTION_DISMISS_STORAGE_KEY)).toBeNull();

    dismissRecommendationDigest(ownerA, regular, "digest-1");
    expect(isRecommendationDigestDismissed(ownerA, regular, "digest-1")).toBe(true);
    expect(getDismissedRecommendationDigest(ownerA, regular)).toBe("digest-1");

    // Different digest resurfaces automatically.
    expect(isRecommendationDigestDismissed(ownerA, regular, "digest-2")).toBe(false);

    // Different scope, hub_scope, or owner manager_id remain unaffected.
    expect(isRecommendationDigestDismissed(ownerA, compact, "digest-1")).toBe(false);
    expect(isRecommendationDigestDismissed(ownerB, regular, "digest-1")).toBe(false);
    expect(isRecommendationDigestDismissed(ownerA2, regular, "digest-1")).toBe(false);

    // Dismissing a newer digest replaces the older digest for the same tuple cleanly.
    dismissRecommendationDigest(ownerA, regular, "digest-2");
    expect(isRecommendationDigestDismissed(ownerA, regular, "digest-2")).toBe(true);
    expect(isRecommendationDigestDismissed(ownerA, regular, "digest-1")).toBe(false);
  });

  it("handles malformed storage data safely without throwing", () => {
    localStorage.setItem(OVERALL_ADOPTION_DISMISS_STORAGE_KEY, "{not-valid-json");
    expect(isRecommendationDigestDismissed(ownerA, regular, "digest-1")).toBe(false);
    dismissRecommendationDigest(ownerA, regular, "digest-1");
    expect(isRecommendationDigestDismissed(ownerA, regular, "digest-1")).toBe(true);
  });
});
