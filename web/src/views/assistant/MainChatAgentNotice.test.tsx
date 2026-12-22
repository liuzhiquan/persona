// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import type { Session } from "../../lib/types";

const mocked = vi.hoisted(() => ({
  mismatch: { actualLauncher: "agyd-us", configuredLauncher: "cxd" } as { actualLauncher: string; configuredLauncher: string } | undefined,
}));

vi.mock("../../lib/assistant-models", async (original) => {
  const mod = await original<typeof import("../../lib/assistant-models")>();
  return {
    ...mod,
    mainChatAgentMismatch: () => mocked.mismatch,
  };
});

vi.mock("../../lib/session-models", () => ({
  assistantCatalogScope: () => "scope",
  assistantLaunchers: () => ({
    info: {
      launchers: [
        { name: "agyd-us", title: "agyd-us" },
        { name: "cxd", title: "cxd" },
      ],
    },
  }),
  readAssistantLaunchers: vi.fn(),
  readModels: vi.fn(),
  useModelLists: () => {},
}));

import { MainChatAgentNotice } from "./MainChatAgentNotice";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const session: Session = {
  machine_id: "m1",
  session_id: "s-dir-1",
  title: "Direction A",
  cwd: "/work",
  status: "idle",
  agent: "agy",
  assistant: true,
  updated_at: "2026-12-19T00:00:00Z",
};

describe("MainChatAgentNotice dismissal", () => {
  let host: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    localStorage.clear();
    mocked.mismatch = { actualLauncher: "agyd-us", configuredLauncher: "cxd" };
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    localStorage.clear();
  });

  it("dismisses the banner per session and launcher pair, persists across remount, and reappears if the pair changes", () => {
    act(() => root.render(<MainChatAgentNotice session={session} isMain={false} />));
    expect(host.querySelector("[data-main-chat-agent-notice]")).not.toBeNull();

    const closeBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("ui-atoms.close")}"]`);
    expect(closeBtn).not.toBeNull();
    act(() => closeBtn!.click());
    expect(host.querySelector("[data-main-chat-agent-notice]")).toBeNull();

    // Remounting with the same mismatch pair stays dismissed.
    act(() => root.unmount());
    root = createRoot(host);
    act(() => root.render(<MainChatAgentNotice session={session} isMain={false} />));
    expect(host.querySelector("[data-main-chat-agent-notice]")).toBeNull();

    // Changing the configured default launcher re-enables the notice for the new pair.
    mocked.mismatch = { actualLauncher: "agyd-us", configuredLauncher: "claude" };
    act(() => root.render(<MainChatAgentNotice session={session} isMain={false} />));
    expect(host.querySelector("[data-main-chat-agent-notice]")).not.toBeNull();
  });
});
