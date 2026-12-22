// "+ Add to outline" (#38708): a message the automatic summary missed goes into its direction's outline by hand, with
// its exact ?at= anchor, a self-contained title the owner can adjust and an optional group. The manager stores it as
// added and locked, so no later summary changes or clears it. A message already in the outline says "✓ In outline".
import { useEffect, useState, useSyncExternalStore } from "react";
import { t } from "../../i18n";
import { outlineClient, outlineLeaves, type OutlineClient } from "../../lib/overview-outline";
import { useOutlineDirection } from "./outline-direction";
import { setOutlineOpen } from "./outline-pin";

export { useOutlineDirection };

/** Anchors already in each direction's outline, read once per direction and kept current by adds from this page. */
const anchors = new Map<string, Set<string>>();
const loading = new Map<string, Promise<void>>();
/** Directions whose read has finished, read or failed: a failed read leaves the message addable. */
const settled = new Set<string>();
const listeners = new Set<() => void>();
let version = 0;

function changed() {
  version++;
  for (const l of listeners) l();
}

function loadAnchors(client: OutlineClient, direction: string): void {
  if (anchors.has(direction) || loading.has(direction)) return;
  const p = client.list({ direction, groupBy: "direction", view: "all" }).then((a) => {
    const set = new Set<string>();
    for (const s of a.sections) for (const n of outlineLeaves(s.nodes)) if (n.sourceMessageAnchor) set.add(n.sourceMessageAnchor);
    anchors.set(direction, set);
    changed();
  }, () => undefined).finally(() => {
    loading.delete(direction);
    settled.add(direction);
    changed();
  });
  loading.set(direction, p);
}

export function isInOutline(direction: string, anchor: string): boolean {
  return Boolean(anchor) && (anchors.get(direction)?.has(anchor) ?? false);
}

function markInOutline(direction: string, anchor: string) {
  const set = anchors.get(direction) ?? new Set<string>();
  set.add(anchor);
  anchors.set(direction, set);
  changed();
}

/** Whether a message is in its direction's outline (it reads the direction once; undefined reads nothing). */
export function useInOutline(direction: string | undefined, anchor: string, client: OutlineClient = outlineClient): boolean {
  useEffect(() => {
    if (direction !== undefined) loadAnchors(client, direction);
  }, [client, direction]);
  useSyncExternalStore((fn) => {
    listeners.add(fn);
    return () => listeners.delete(fn);
  }, () => version, () => 0);
  return direction !== undefined && isInOutline(direction, anchor);
}

/** Whether a direction's read has finished, so "not in the outline" is known rather than not yet read. */
export function outlineAnchorsRead(direction: string): boolean {
  return anchors.has(direction) || settled.has(direction);
}

/** Tests only. */
export function resetOutlineAnchorsForTest(): void {
  anchors.clear();
  loading.clear();
  settled.clear();
  changed();
}

/** The default title: the message's first line, trimmed to fit an outline row. */
export function draftOutlineTitle(text: string): string {
  const line = text.split("\n").map((l) => l.replace(/^[#>*\-\s]+/, "").trim()).find(Boolean) ?? "";
  return line.length > 80 ? `${line.slice(0, 79)}…` : line;
}

export interface AddToOutlineFormProps {
  /** The direction ("" the main conversation) and the conversation the message is in. */
  direction: string;
  conversation: string;
  /** The message's ?at= anchor. */
  anchor: string;
  /** The message text the title is drafted from. */
  text: string;
  onDone: () => void;
  /** The placement the form is opened from (`core/message.add-to-outline` in the message footer). */
  placementId?: string;
  client?: OutlineClient;
}

/** The small form "+ Add to outline" opens: the drafted title and an optional group, then Add. */
export function AddToOutlineForm({ direction, conversation, anchor, text, onDone, placementId, client = outlineClient }: AddToOutlineFormProps) {
  const [title, setTitle] = useState(() => draftOutlineTitle(text));
  const [group, setGroup] = useState("");
  const [state, setState] = useState<"idle" | "saving" | "failed">("idle");
  const add = async () => {
    if (!title.trim()) return;
    setState("saving");
    try {
      await client.add({ directionId: direction, title: title.trim(), groupTitle: group, sourceConversationId: conversation, sourceMessageAnchor: anchor, sourceKind: "chat", kind: "question", status: "concluded" });
      markInOutline(direction, anchor);
      onDone();
    } catch {
      setState("failed");
    }
  };
  return (
    <form data-outline-add="" data-ui-placement={placementId} onSubmit={(e) => { e.preventDefault(); void add(); }} className="flex flex-wrap items-center gap-1.5 rounded-control bg-inset p-1.5">
      <input autoFocus value={title} onChange={(e) => setTitle(e.target.value)} aria-label={t("direction-outline.add_title")} placeholder={t("direction-outline.add_title")}
        onKeyDown={(e) => e.key === "Escape" && onDone()} className="min-w-0 flex-[2] rounded-control bg-field px-1.5 py-0.5 text-submeta text-ink outline-none" />
      <input value={group} onChange={(e) => setGroup(e.target.value)} aria-label={t("direction-outline.add_group")} placeholder={t("direction-outline.add_group")}
        className="min-w-0 flex-1 rounded-control bg-field px-1.5 py-0.5 text-submeta text-ink outline-none" />
      <button type="submit" disabled={!title.trim() || state === "saving"} className="rounded-control bg-accent px-2 py-0.5 text-submeta text-white disabled:opacity-60">
        {t("direction-outline.add_submit")}
      </button>
      <button type="button" onClick={onDone} className="rounded-control px-2 py-0.5 text-submeta text-ink-3 hover:bg-hover">{t("direction-outline.add_cancel")}</button>
      {state === "failed" && <span role="alert" className="text-submeta text-red">{t("direction-outline.add_failed")}</span>}
    </form>
  );
}

export interface MessageOutlineActionProps {
  /** The conversation the message is in; undefined (not a Persona conversation) draws nothing. */
  conversation?: string;
  /** The message's ?at= anchor (a reply's item id, or the owner's message id). */
  anchor?: string;
  text: string;
  client?: OutlineClient;
}

/** "+ Add to outline" under a message of a direction's or the main conversation; "✓ In outline" once it is there. */
export function MessageOutlineAction({ conversation, anchor, text, client = outlineClient }: MessageOutlineActionProps) {
  const direction = useOutlineDirection(conversation);
  const [adding, setAdding] = useState(false);
  const inOutline = useInOutline(direction, anchor ?? "", client);
  if (direction === undefined || !conversation || !anchor || !text.trim()) return null;
  if (adding) return <div className="mt-1"><AddToOutlineForm direction={direction} conversation={conversation} anchor={anchor} text={text} onDone={() => setAdding(false)} client={client} /></div>;
  return (
    <div data-outline-message={inOutline ? "in" : "out"} className={`mt-0.5 flex ${inOutline ? "" : "opacity-0 transition-opacity group-hover/msg:opacity-100 focus-within:opacity-100"}`}>
      <button type="button" onClick={() => (inOutline ? setOutlineOpen(conversation, true) : setAdding(true))}
        className={`rounded-control px-1 py-0.5 text-submeta transition-colors hover:bg-hover ${inOutline ? "text-accent" : "text-ink-3 hover:text-ink"}`}>
        {inOutline ? `✓ ${t("direction-outline.in_outline")}` : `+ ${t("direction-outline.add")}`}
      </button>
    </div>
  );
}
