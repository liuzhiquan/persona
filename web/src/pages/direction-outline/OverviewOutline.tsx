// The Overview's outline (#38708): every active direction, grouped by direction by default, each header leading to its
// direction's detail page (which opens on the daily feed), each row to its source conversation.
import { useShownManager } from "../../lib/manager-choice";
import { useStore } from "../../lib/store";
import { DirectionOutline } from "./DirectionOutline";
import { openOutlineDirection, openOutlineRow } from "./outline-routes";

// The Overview shows the current assistant's outline: its reads and changes name that manager, a switch to another
// reads afresh, and a row or header opens that manager's conversation or direction (not the default's).
export default function OverviewOutline() {
  const main = useStore((s) => s.assistant?.main);
  const manager = useShownManager();
  return (
    <DirectionOutline place="overview" manager={manager}
      onOpen={(target) => openOutlineRow(target, main, manager)} onOpenDirection={(d) => openOutlineDirection(d, main, manager)} />
  );
}

/** A direction's detail page embeds its outline as the daily feed (today / yesterday / earlier). */
export function DirectionDetailOutline({ direction, manager }: { direction: string; manager?: string }) {
  const main = useStore((s) => s.assistant?.main);
  // the page's manager (`?manager=`, else the current assistant), never just the switcher's pick
  const shown = useShownManager();
  const owner = manager || shown;
  return <DirectionOutline place="direction-detail" direction={direction} manager={owner} onOpen={(target) => openOutlineRow(target, main, owner)} />;
}
