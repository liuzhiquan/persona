// The outline pinned to the top of a conversation (#38708): a direction's conversation shows that direction's outline,
// the main conversation its own with "Show all". It stays above the messages as they scroll, closes with its ×, and the
// slim bar it leaves behind ("Open outline") brings it back; the choice is kept per conversation (outline-pin.ts).
import { t } from "../../i18n";
import { Icon } from "../../ui/icons";
import { DirectionOutline, type OutlineOpenTarget } from "./DirectionOutline";
import { useOutlineOpen } from "./outline-pin";
import { openOutlineRow, outlineBackAddress } from "./outline-routes";

export interface PinnedOutlineProps {
  /** The conversation the pin belongs to: a direction's or the main one; undefined draws nothing (any other chat). */
  conversation?: string;
  /** The main conversation's outline is its own ("" direction) with "Show all"; a direction's is that direction's. */
  main: boolean;
  /** The main conversation's id, which a row with no conversation of its own opens. */
  mainConversation?: string;
  /** The manager the conversation belongs to: the outline reads and changes its rows, and a row opens its conversations. */
  manager?: string;
  /** Tests: where a row leads. */
  onOpen?: (target: OutlineOpenTarget) => void;
}

export function PinnedOutline({ conversation, main, mainConversation, manager, onOpen }: PinnedOutlineProps) {
  const [open, setOpen] = useOutlineOpen(conversation ?? "");
  if (!conversation) return null;
  const back = outlineBackAddress();
  if (!open) {
    // Closed, it leaves a slim bar at the top of the page that opens it again (and leads back after a jump from a row).
    return (
      <div data-pinned-outline="closed" className="flex shrink-0 items-center gap-1 border-b border-line px-5 py-0.5 sm:px-8">
        <button type="button" data-open-outline="" onClick={() => setOpen(true)} className={BAR_BUTTON}>
          <Icon name="list-tree" size={13} aria-hidden />
          {t("direction-outline.open")}
        </button>
        {back && <BackButton />}
      </div>
    );
  }
  return (
    <div data-pinned-outline="open" className="max-h-[45vh] shrink-0 overflow-y-auto border-b border-line bg-page px-5 pt-2 pb-2 sm:px-8">
      {back && <BackButton />}
      <DirectionOutline place={main ? "main-chat" : "direction-chat"} direction={main ? "" : conversation} manager={manager}
        onOpen={onOpen ?? ((target) => openOutlineRow(target, mainConversation, manager))} onClose={() => setOpen(false)} />
    </div>
  );
}

const BAR_BUTTON = "flex items-center gap-1 rounded-control px-1.5 py-0.5 text-submeta text-ink-3 transition-colors hover:bg-hover hover:text-ink";

/** "Back to outline", after a jump from an outline row: back to the page the row was on. */
function BackButton() {
  return (
    <button type="button" data-outline-back="" onClick={() => history.back()} className={BAR_BUTTON}>
      <Icon name="chevronLeft" size={13} aria-hidden />
      {t("direction-outline.back_to_outline")}
    </button>
  );
}
