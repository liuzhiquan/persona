// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { CatalogItem } from "../../lib/extension-market";
import { StarterPackCard } from "./StarterPackCard";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

const samplePack = (overrides: Partial<CatalogItem> = {}): CatalogItem => ({
  market: "official",
  market_name: "官方扩展",
  id: "essentials-pack",
  name: "常用合集",
  version: "0.1.0",
  kind: "extension_pack",
  pack_member_count: 6,
  description: "一次装好六个日常常用的官方扩展。",
  ...overrides,
});

beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  document.body.innerHTML = "";
});

describe("StarterPackCard", () => {
  it("renders title, recommendation pill, member count, description, and single primary CTA", () => {
    const onPreview = vi.fn();
    const onDismiss = vi.fn();
    act(() => root.render(<StarterPackCard pack={samplePack()} onPreview={onPreview} onDismiss={onDismiss} />));

    const card = host.querySelector<HTMLElement>('[data-testid="starter-pack-card"]');
    expect(card).not.toBeNull();
    expect(card!.textContent).toContain("常用合集");
    expect(card!.textContent).toContain("官方推荐");
    expect(card!.textContent).toContain("含 6 个常用扩展");
    expect(card!.textContent).toContain("一次装好六个日常常用的官方扩展。");

    const previewBtn = host.querySelector<HTMLButtonElement>('[data-testid="starter-pack-preview"]')!;
    const dismissBtn = host.querySelector<HTMLButtonElement>('[data-testid="starter-pack-dismiss"]')!;
    expect(previewBtn.textContent).toContain("预览并安装");
    expect(dismissBtn.textContent).toContain("暂不安装");
    expect(previewBtn.className).toContain("whitespace-nowrap");
    expect(dismissBtn.className).toContain("whitespace-nowrap");
    expect(previewBtn.className).toContain("bg-ink");
    expect(dismissBtn.className).not.toContain("bg-ink");

    act(() => previewBtn.click());
    expect(onPreview).toHaveBeenCalledOnce();
    act(() => dismissBtn.click());
    expect(onDismiss).toHaveBeenCalledOnce();
  });

  it("uses localized fallback copy when description is missing and marks compact variant", () => {
    act(() =>
      root.render(
        <StarterPackCard
          pack={samplePack({ description: "", pack_member_count: undefined })}
          compact
          onPreview={() => {}}
          onDismiss={() => {}}
        />,
      ),
    );
    const card = host.querySelector<HTMLElement>('[data-testid="starter-pack-card"]')!;
    expect(card.getAttribute("data-starter-pack-compact")).toBe("1");
    expect(card.textContent).toContain("一次装好日常高频使用的官方扩展");
    expect(card.textContent).not.toContain("含 6 个常用扩展");
  });
});
