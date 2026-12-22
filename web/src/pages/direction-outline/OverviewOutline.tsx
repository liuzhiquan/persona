// The Overview's outline (#38708): every active direction, grouped by direction by default, each header leading to its
// direction's detail page (which opens on the daily feed), each row to its source conversation.
import { useStore } from "../../lib/store";
import { DirectionOutline } from "./DirectionOutline";
import { openOutlineDirection, openOutlineRow } from "./outline-routes";

export default function OverviewOutline() {
  const main = useStore((s) => s.assistant?.main);
  return (
    <DirectionOutline place="overview" onOpen={(target) => openOutlineRow(target, main)} onOpenDirection={(d) => openOutlineDirection(d, main)} />
  );
}

/** A direction's detail page embeds its outline as the daily feed (today / yesterday / earlier). */
export function DirectionDetailOutline({ direction, manager }: { direction: string; manager?: string }) {
  const main = useStore((s) => s.assistant?.main);
  return <DirectionOutline place="direction-detail" direction={direction} onOpen={(target) => openOutlineRow(target, main, manager)} />;
}
