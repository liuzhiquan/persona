// The sidebar's way to the paged session list (PagedSessionList.tsx): a chunk of its own, with the list virtualizer it
// brings, so the first screen carries neither (src/startup-preload.ts FIRST_SCREEN_BUDGET). The list's rows come from
// the hub anyway: its chunk is asked for at the same time, and until both are in the sidebar shows what it showed.
import { useEffect, useState } from "react";
import { lazyPage } from "../../lib/lazy-page";
import type { PagedSessionList as List } from "./PagedSessionList";

export type { PagedQuickFilters } from "./PagedSessionList";

const Chunk = lazyPage(() => import("./PagedSessionList").then((m) => m.PagedSessionList));
export const PagedSessionList = Chunk as typeof List;

/** Whether the list can be drawn, asking for its chunk once `wanted`. "failed" (an offline page, a redeployed hub): the
 *  caller draws the complete list, which needs no chunk; the next mount asks again. */
export function usePagedListChunk(wanted: boolean): "in" | "coming" | "failed" {
  const [state, setState] = useState<"in" | "coming" | "failed">(() => (Chunk.ready() ? "in" : "coming"));
  useEffect(() => {
    if (!wanted || state !== "coming") return;
    let live = true;
    Chunk.preload().then(() => live && setState("in"), () => live && setState("failed"));
    return () => {
      live = false;
    };
  }, [wanted, state]);
  return state;
}
