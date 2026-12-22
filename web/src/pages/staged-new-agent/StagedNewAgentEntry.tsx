// Lazy route entry for the Labs-gated staged /agents/new page (#38552).
// Keeps the staged page and its transitive chunk map completely off the first screen.
import { createElement, type ReactNode } from "react";
import { lazyPage } from "../../lib/lazy-page";
import type { StagedNewAgentPageProps } from "./StagedNewAgentPage";

const StagedNewAgentRoute = lazyPage(
  () => import("./staged-loader").then((m) => m.loadStagedNewAgentRoute()),
);

export function stagedNewAgentLabOn(): boolean {
  try {
    return localStorage.getItem("persona.labs.staged_new_agent") === "1";
  } catch {
    return false;
  }
}

export function stagedNewAgentRouteNode(props: StagedNewAgentPageProps): ReactNode {
  return createElement(StagedNewAgentRoute, { key: `agent-new:${props.presetRev ?? 0}`, ...props });
}
