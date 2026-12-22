// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n } from "../../i18n";
import { shownManager } from "../../lib/manager-choice";
import { parseOutlineAnswer, type OutlineClient } from "../../lib/overview-outline";

const storeState = vi.hoisted(() => ({ current: { assistant: { main: "main-1", leaders: ["dir-1"] } } as Record<string, unknown> }));
vi.mock("../../lib/store", () => ({ useStore: (pick: (s: unknown) => unknown) => pick(storeState.current) }));
// The footer projection (its runtime path is MessageOutline.placements.test.tsx): placed unless a test hides it.
const footer = vi.hoisted(() => ({ visibility: "pinned" as "pinned" | "more" | "hidden" }));
vi.mock("../shell/chat/message-action-model", () => ({
  useMessageFooter: () => ({ visibility: { "core/message.add-to-outline": footer.visibility } }),
}));

import { resetOutlineAnchorsForTest } from "../../pages/direction-outline/AddToOutline";
import { MessageOutlineSlot } from "./MessageOutlineSlot";
import { isOutlineOpen, resetOutlinePinForTest, setOutlineOpen } from "../../pages/direction-outline/outline-pin";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root;
let host: HTMLDivElement;
beforeAll(async () => {
  await initI18n("en");
});
beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  localStorage.clear();
  resetOutlinePinForTest();
  resetOutlineAnchorsForTest();
  footer.visibility = "pinned";
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

const render = async (node: React.ReactNode) => act(async () => { root.render(node); });
const button = (text: string) => [...host.querySelectorAll("button")].find((b) => b.textContent?.includes(text))!;
const press = async (el: Element | null | undefined) => act(async () => { (el as HTMLElement).click(); });
// The host (MessageActions) draws the face of the registered placement.
const face = ({ label, open }: { label: string; open: () => void }) => <button type="button" onClick={open}>{label}</button>;

function client(over: Partial<OutlineClient> = {}): OutlineClient {
  return {
    list: vi.fn(async () => parseOutlineAnswer({ sections: [] })),
    add: vi.fn(async () => ({}) as never),
    ...over,
  } as unknown as OutlineClient;
}

const known = (anchor: string) => client({
  list: vi.fn(async () => parseOutlineAnswer({ sections: [{ key: "dir-1", nodes: [{ id: "n", kind: "question", source_message_anchor: anchor }] }] })),
});

describe("MessageOutlineSlot", () => {
  it("draws the host's face, adds through the form, then says the message is in the outline", async () => {
    const c = client();
    await render(<MessageOutlineSlot placementId="core/message.add-to-outline" conversation="dir-1" anchor="item-7" text="Why did the job stop" client={c}>{face}</MessageOutlineSlot>);
    expect(host.querySelector('[data-ui-placement="core/message.add-to-outline"]')?.getAttribute("data-outline-message")).toBe("out");
    await press(button("Add to outline"));
    await press(host.querySelector('[data-outline-add] button[type="submit"]'));
    expect(c.add).toHaveBeenCalledWith(expect.objectContaining({ directionId: "dir-1", sourceConversationId: "dir-1", sourceMessageAnchor: "item-7", title: "Why did the job stop" }));
    expect(host.querySelector('[data-outline-message="in"]')).not.toBeNull();
    setOutlineOpen("dir-1", false);
    await press(button("In outline"));
    expect(isOutlineOpen("dir-1")).toBe(true);
  });

  it("reads nothing for a chat that is not a direction's or the main one, nor for another manager's", async () => {
    const c = client();
    await render(<MessageOutlineSlot conversation="other" anchor="item-1" text="hello" client={c}>{face}</MessageOutlineSlot>);
    await render(<MessageOutlineSlot conversation="dir-1" anchor="item-1" text="hello" manager="another-manager" client={c}>{face}</MessageOutlineSlot>);
    expect(host.querySelector("[data-outline-message]")).toBeNull();
    expect(c.list).not.toHaveBeenCalled();
    await render(<MessageOutlineSlot conversation="dir-1" anchor="item-1" text="hello" manager={shownManager()} client={c}>{face}</MessageOutlineSlot>);
    expect(host.querySelector('[data-outline-message="out"]')).not.toBeNull();
    expect(c.list).toHaveBeenCalledWith(expect.objectContaining({ direction: "dir-1" }));
  });

  it("opened from a menu: shows the form once the outline is read; Cancel closes it", async () => {
    const onClose = vi.fn();
    await render(<MessageOutlineSlot conversation="dir-1" anchor="item-2" text="Fresh question" opened onClose={onClose} client={client()} />);
    expect(host.querySelector("[data-outline-add]")).not.toBeNull();
    expect(host.querySelector("[data-outline-message]")).toBeNull();
    await press(button("Cancel"));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("draws no form while the placement is hidden", async () => {
    footer.visibility = "hidden";
    await render(<MessageOutlineSlot conversation="dir-1" anchor="item-2" text="Fresh question" opened onClose={() => {}} client={client()} />);
    expect(host.querySelector("[data-outline-add]")).toBeNull();
  });

  it("opened from a menu: a message already in the outline opens the conversation's outline instead", async () => {
    setOutlineOpen("dir-1", false);
    const onClose = vi.fn();
    await render(<MessageOutlineSlot conversation="dir-1" anchor="item-2" text="Fresh question" opened onClose={onClose} client={known("item-2")} />);
    expect(host.querySelector("[data-outline-add]")).toBeNull();
    expect(isOutlineOpen("dir-1")).toBe(true);
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("opened from a menu: a failed read still offers the form; an unusable chat closes at once", async () => {
    await render(<MessageOutlineSlot conversation="dir-1" anchor="item-3" text="Offline" opened onClose={() => {}} client={client({ list: vi.fn(async () => { throw new Error("offline"); }) })} />);
    await act(async () => { await Promise.resolve(); });
    expect(host.querySelector("[data-outline-add]")).not.toBeNull();
    const onClose = vi.fn();
    await render(<MessageOutlineSlot conversation="other" anchor="item-3" text="x" opened onClose={onClose} client={client()} />);
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
