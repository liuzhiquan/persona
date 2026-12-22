// @vitest-environment jsdom
// /reviews is shared: a week's page is this module's, every other id is a shared review's (sharing/).
import { afterEach, beforeEach, expect, it } from "vitest";
import { connectModuleHub, MODULES_FEATURE, registerModule, resetModulesForTest } from "../../core/module-host";
import { parse } from "../../lib/router";
import { getState, reset as resetStore, subscribe } from "../../lib/store";
import { weeklyReview } from "./module";

beforeEach(() => {
  connectModuleHub(getState, subscribe);
  resetModulesForTest();
  registerModule(weeklyReview);
  Object.assign(getState(), { loaded: true, features: [MODULES_FEATURE, "module.weekly-review"] });
});
afterEach(() => {
  resetModulesForTest();
  resetStore();
});

it("takes a week's address and leaves shared reviews theirs", () => {
  expect(parse("/review-center")).toEqual({ name: "review-center" });
  expect(parse("/review-center/rev-70")).toEqual({ name: "review-center", id: "rev-70" });
  expect(parse("/reviews")).toEqual({ name: "review-center" });
  expect(parse("/reviews/rev-70")).toEqual({ name: "review-center", id: "rev-70" });
  expect(parse("/reviews/f835f68147ed149955bd4b18c776d269")).toEqual({ name: "review-center", id: "f835f68147ed149955bd4b18c776d269" });
  expect(parse("/reviews/2026-W49")).toEqual({ name: "module", module: "weekly-review", base: "reviews", path: ["2026-W49"] });
  expect(parse("/reviews/2026-W49/call/call_9")).toEqual({
    name: "module",
    module: "weekly-review",
    base: "reviews",
    path: ["2026-W49", "call", "call_9"],
  });
});
