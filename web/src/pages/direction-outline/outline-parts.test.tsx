// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n } from "../../i18n";
import { parseOutlineAnswer, type OutlineClient, type OutlinePromptConfig } from "../../lib/overview-outline";

const navigateMock = vi.hoisted(() => vi.fn());
const storeState = vi.hoisted(() => ({ current: { assistant: { main: "main-1", leaders: ["dir-1"] } } as Record<string, unknown> }));
vi.mock("../../lib/router", async (original) => ({ ...await original<typeof import("../../lib/router")>(), navigate: navigateMock }));
vi.mock("../../lib/store", () => ({ useStore: (pick: (s: unknown) => unknown) => pick(storeState.current) }));

import { AddToOutlineForm, draftOutlineTitle, MessageOutlineAction, resetOutlineAnchorsForTest } from "./AddToOutline";
import { OutlineRules } from "./OutlineRules";
import { PinnedOutline } from "./PinnedOutline";
import { isOutlineOpen, resetOutlinePinForTest, setOutlineOpen } from "./outline-pin";
import { OUTLINE_BACK, openOutlineDirection, openOutlineRow, outlineBackAddress, outlineDirectionRoute, outlineRowRoute } from "./outline-routes";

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
  navigateMock.mockReset();
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

const render = async (node: React.ReactNode) => act(async () => { root.render(node); });
const button = (text: string) => [...host.querySelectorAll("button")].find((b) => b.textContent?.includes(text))!;
const press = async (el: Element | null | undefined) => act(async () => { (el as HTMLElement).click(); });
async function type(el: HTMLInputElement | HTMLTextAreaElement, value: string) {
  await act(async () => {
    const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    Object.getOwnPropertyDescriptor(proto, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

function config(extra: Partial<OutlinePromptConfig> = {}): OutlinePromptConfig {
  return { scope: "global", customInstructions: "", requireExplicitSubject: true, inherited: true, inheritedFrom: "default", updatedAt: null, effectivePrompt: "FULL PROMPT", ...extra };
}

function client(over: Partial<OutlineClient> = {}): OutlineClient {
  return {
    list: vi.fn(async () => parseOutlineAnswer({ sections: [] })),
    add: vi.fn(async () => ({}) as never),
    prompt: vi.fn(async (scope: string) => config({ scope })),
    putPrompt: vi.fn(async (scope: string, text: string, subject: boolean) => config({ scope, customInstructions: text, requireExplicitSubject: subject, inherited: false })),
    resetPrompt: vi.fn(async (scope: string) => config({ scope })),
    ...over,
  } as unknown as OutlineClient;
}

describe("OutlineRules", () => {
  it("edits, saves and resets the global and a direction's rules", async () => {
    const c = client();
    await render(<OutlineRules client={c} direction="dir-1" onDone={() => {}} />);
    expect(c.prompt).toHaveBeenCalledWith("dir-1", undefined);
    expect(host.textContent).toContain("Items you added or edited by hand are never changed");
    expect(host.textContent).toContain("Uses the built-in rules");
    await type(host.querySelector("textarea")!, "Group by experiment");
    await press(button("Save"));
    expect(c.putPrompt).toHaveBeenCalledWith("dir-1", "Group by experiment", true, undefined);
    expect(host.textContent).toContain("Saved");
    await press(button("Restore default"));
    expect(c.resetPrompt).toHaveBeenCalledWith("dir-1", undefined);
    const select = host.querySelector("select")!;
    await act(async () => {
      select.value = "global";
      select.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(c.prompt).toHaveBeenLastCalledWith("global", undefined);
  });

  it("holds the scope while a write is out, and drops a slow answer for another scope", async () => {
    let done!: () => void;
    const c = client({
      putPrompt: vi.fn((scope: string, text: string) => new Promise<OutlinePromptConfig>((resolve) => {
        done = () => resolve(config({ scope, customInstructions: text, inherited: false }));
      })),
      prompt: vi.fn(async (scope: string) => config({ scope, customInstructions: `rules of ${scope}` })),
    });
    await render(<OutlineRules client={c} manager="m2" direction="dir-1" directions={[{ id: "dir-2", label: "Direction two" }]} onDone={() => {}} />);
    expect(c.prompt).toHaveBeenCalledWith("dir-1", "m2");
    await type(host.querySelector("textarea")!, "A's rules");
    await press(button("Save"));
    expect(c.putPrompt).toHaveBeenCalledWith("dir-1", "A's rules", true, "m2");
    const select = host.querySelector("select")!;
    expect(select.disabled).toBe(true);
    // a change of scope that still gets through (the select re-enabled by another path) must not take A's answer
    await act(async () => {
      select.disabled = false;
      select.value = "dir-2";
      select.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(host.querySelector("textarea")!.value).toBe("rules of dir-2");
    await act(async () => { done(); });
    expect(host.querySelector("textarea")!.value).toBe("rules of dir-2");
    expect(host.textContent).not.toContain("Saved");
    expect(host.querySelector("select")!.disabled).toBe(false);
  });

  it("goes back to the global rules when the manager changes, never reading or saving the old manager's direction", async () => {
    const c = client({ prompt: vi.fn(async (scope: string) => config({ scope, customInstructions: `rules of ${scope}` })) });
    const dirs = [{ id: "dir-2", label: "Direction two" }];
    await render(<OutlineRules client={c} manager="m1" directions={dirs} onDone={() => {}} />);
    await act(async () => {
      const select = host.querySelector("select")!;
      select.value = "dir-2";
      select.dispatchEvent(new Event("change", { bubbles: true }));
    });
    expect(c.prompt).toHaveBeenLastCalledWith("dir-2", "m1");
    // the new manager's directions are not read yet, then they are and hold an id like the old one's
    await render(<OutlineRules client={c} manager="m2" directions={[]} onDone={() => {}} />);
    await render(<OutlineRules client={c} manager="m2" directions={dirs} onDone={() => {}} />);
    expect(host.querySelector("select")!.value).toBe("global");
    await press(button("Save"));
    expect(c.putPrompt).toHaveBeenLastCalledWith("global", "rules of global", true, "m2");
    expect((c.prompt as ReturnType<typeof vi.fn>).mock.calls.filter(([, m]) => m === "m2").map(([scope]) => scope)).toEqual(["global"]);
  });

  it("goes back to the global rules when the directions offered no longer hold the scope picked", async () => {
    const c = client();
    await render(<OutlineRules client={c} manager="m1" directions={[{ id: "dir-2", label: "Direction two" }]} onDone={() => {}} />);
    await act(async () => {
      const select = host.querySelector("select")!;
      select.value = "dir-2";
      select.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await render(<OutlineRules client={c} manager="m1" directions={[{ id: "dir-3", label: "Direction three" }]} onDone={() => {}} />);
    expect(host.querySelector("select")!.value).toBe("global");
    expect(c.prompt).toHaveBeenLastCalledWith("global", "m1");
  });

  it("says when saving fails", async () => {
    const c = client({ putPrompt: vi.fn(async () => { throw new Error("no"); }) });
    await render(<OutlineRules client={c} onDone={() => {}} />);
    await press(button("Save"));
    expect(host.textContent).toContain("Couldn't save");
  });
});

describe("Add to outline", () => {
  it("drafts a title from the message's first line", () => {
    expect(draftOutlineTitle("\n## Loss went up\nmore")).toBe("Loss went up");
    expect(draftOutlineTitle("x".repeat(100))).toHaveLength(80);
  });

  it("adds the message with its anchor, title and group, then says it is in the outline", async () => {
    const c = client();
    await render(<MessageOutlineAction conversation="dir-1" anchor="item-7" text="Why did the job stop" client={c} />);
    expect(host.querySelector('[data-outline-message="out"]')).not.toBeNull();
    await press(button("Add to outline"));
    await type(host.querySelectorAll("input")[1] as HTMLInputElement, "Job checks");
    await press(button("Add"));
    expect(c.add).toHaveBeenCalledWith(expect.objectContaining({ directionId: "dir-1", title: "Why did the job stop", groupTitle: "Job checks", sourceConversationId: "dir-1", sourceMessageAnchor: "item-7" }));
    expect(host.querySelector('[data-outline-message="in"]')?.textContent).toContain("In outline");
    setOutlineOpen("dir-1", false);
    await press(button("In outline"));
    expect(isOutlineOpen("dir-1")).toBe(true);
  });

  it("knows a message already in the outline, files the main conversation under \"\", and skips other chats", async () => {
    const c = client({ list: vi.fn(async () => parseOutlineAnswer({ sections: [{ key: "", nodes: [{ id: "n", kind: "question", source_message_anchor: "item-1" }] }] })) });
    await render(<MessageOutlineAction conversation="main-1" anchor="item-1" text="hello" client={c} />);
    expect(c.list).toHaveBeenCalledWith(expect.objectContaining({ direction: "" }));
    expect(host.querySelector('[data-outline-message="in"]')).not.toBeNull();
    await render(<MessageOutlineAction conversation="other" anchor="item-1" text="hello" client={c} />);
    expect(host.querySelector("[data-outline-message]")).toBeNull();
  });

  it("keeps the form open with an error when adding fails, and Cancel closes it", async () => {
    const done = vi.fn();
    const c = client({ add: vi.fn(async () => { throw new Error("no"); }) });
    await render(<AddToOutlineForm direction="dir-1" conversation="dir-1" anchor="a" text="T" onDone={done} client={c} />);
    await press(button("Add"));
    expect(host.textContent).toContain("Couldn't add");
    expect(done).not.toHaveBeenCalled();
    await press(button("Cancel"));
    expect(done).toHaveBeenCalled();
  });
});

describe("pinned outline", () => {
  it("is open by default, closes with ×, leaves an Open outline bar, and reopens", async () => {
    await render(<PinnedOutline conversation="dir-1" main={false} onOpen={() => {}} />);
    expect(host.querySelector('[data-pinned-outline="open"]')).not.toBeNull();
    expect(host.querySelector("[data-direction-outline]")?.getAttribute("data-direction-outline")).toBe("direction-chat");
    await press(host.querySelector('[aria-label="Close outline"]'));
    expect(host.querySelector('[data-pinned-outline="closed"]')).not.toBeNull();
    expect(localStorage.getItem("persona.outline.closed.dir-1")).toBe("1");
    await press(host.querySelector("[data-open-outline]"));
    expect(host.querySelector('[data-pinned-outline="open"]')).not.toBeNull();
    expect(localStorage.getItem("persona.outline.closed.dir-1")).toBeNull();
  });

  it("draws the main conversation's own outline and nothing for other chats", async () => {
    await render(<PinnedOutline conversation="main-1" main onOpen={() => {}} />);
    expect(host.querySelector("[data-direction-outline]")?.getAttribute("data-direction-outline")).toBe("main-chat");
    await render(<PinnedOutline main={false} onOpen={() => {}} />);
    expect(host.querySelector("[data-pinned-outline]")).toBeNull();
  });

  it("offers Back to outline after a jump from a row", async () => {
    history.replaceState({ [OUTLINE_BACK]: "/" }, "");
    await render(<PinnedOutline conversation="dir-1" main={false} onOpen={() => {}} />);
    expect(host.querySelector("[data-outline-back]")).not.toBeNull();
    history.replaceState(null, "");
  });
});

describe("outline routes", () => {
  it("opens the source conversation at its anchor, or the main conversation", () => {
    expect(outlineRowRoute({ conversation: "c1", at: "item-2" })).toMatchObject({ name: "persona", sid: "c1", at: "item-2" });
    expect(outlineRowRoute({ conversation: "", at: "" }, "main-1")).toMatchObject({ name: "persona", sid: "main-1" });
    expect(outlineRowRoute({ conversation: "", at: "" })).toBeNull();
    openOutlineRow({ conversation: "c1", at: "item-2", node: {} as never });
    expect(navigateMock).toHaveBeenCalledWith(expect.objectContaining({ sid: "c1" }), false, { [OUTLINE_BACK]: expect.any(String) });
  });

  it("opens a direction's detail page, and the main conversation for its own header", () => {
    expect(outlineDirectionRoute("dir-1")).toEqual({ name: "tasks", direction: "dir-1" });
    openOutlineDirection("dir-1");
    expect(navigateMock).toHaveBeenLastCalledWith({ name: "tasks", direction: "dir-1" });
    openOutlineDirection("", "main-1");
    expect(navigateMock).toHaveBeenLastCalledWith(expect.objectContaining({ sid: "main-1" }));
    expect(outlineBackAddress({ [OUTLINE_BACK]: "/x" })).toBe("/x");
    expect(outlineBackAddress(null)).toBeNull();
  });
});
