// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { KBEntry } from "../../../lib/kb";
import { safeHttpUrl, todayCalendarEvents } from "./TodayMeetingsSection";

const mocks = vi.hoisted(() => ({
  events: [] as KBEntry[],
  recordings: [] as KBEntry[],
  navigated: [] as string[],
}));

vi.mock("../../../lib/api", async (orig) => ({
  ...(await orig<typeof import("../../../lib/api")>()),
  api: vi.fn(async (path: string) => {
    if (path === "/kb/events") return { items: mocks.events };
    if (path === "/kb/recordings") return { items: mocks.recordings };
    if (path === "/recordings") return { now: [] };
    if (path === "/assistant") return { meeting_transcription_ready: true };
    if (path === "/extensions/-/speech-setup") throw new Error("404");
    return {};
  }),
}));

vi.mock("../../../lib/router", async (orig) => ({
  ...(await orig<typeof import("../../../lib/router")>()),
  navigate: vi.fn((path: string) => {
    mocks.navigated.push(path);
  }),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

function localIso(offsetDays: number, hour: number, minute: number): string {
  const now = new Date();
  return new Date(now.getFullYear(), now.getMonth(), now.getDate() + offsetDays, hour, minute, 0, 0).toISOString();
}

beforeEach(() => {
  vi.resetModules();
  localStorage.clear();
  mocks.events = [];
  mocks.recordings = [];
  mocks.navigated = [];
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

describe("TodayMeetingsSection helpers", () => {
  it("accepts only http/https URLs without control characters", () => {
    expect(safeHttpUrl("https://meetings.example.com/j/123456")).toBe("https://meetings.example.com/j/123456");
    expect(safeHttpUrl("http://meetings.example.com/room")).toBe("http://meetings.example.com/room");
    expect(safeHttpUrl("javascript:alert(1)")).toBeNull();
    expect(safeHttpUrl("data:text/html,<script>alert(1)</script>")).toBeNull();
    expect(safeHttpUrl("vbscript:msgbox(1)")).toBeNull();
    expect(safeHttpUrl("https://meetings.example.com/\nfoo")).toBeNull();
    expect(safeHttpUrl("")).toBeNull();
  });

  it("keeps events starting today or spanning into today and excludes other days", () => {
    const now = new Date(2026, 11, 21, 12, 0, 0, 0).getTime();
    const events: KBEntry[] = [
      { kind: "events", id: "yesterday", name: "Yesterday", relevance: 0, start_at: new Date(2026, 11, 20, 10, 0).toISOString(), end_at: new Date(2026, 11, 20, 11, 0).toISOString() },
      { kind: "events", id: "overnight", name: "Overnight", relevance: 0, start_at: new Date(2026, 11, 20, 23, 0).toISOString(), end_at: new Date(2026, 11, 21, 1, 0).toISOString() },
      { kind: "events", id: "today-late", name: "Afternoon", relevance: 0, start_at: new Date(2026, 11, 21, 16, 30).toISOString(), end_at: new Date(2026, 11, 21, 18, 0).toISOString() },
      { kind: "events", id: "today-early", name: "Morning", relevance: 0, start_at: new Date(2026, 11, 21, 9, 0).toISOString() },
      { kind: "events", id: "tomorrow", name: "Tomorrow", relevance: 0, start_at: new Date(2026, 11, 22, 9, 0).toISOString() },
    ];
    expect(todayCalendarEvents(events, now).map((e) => e.id)).toEqual(["overnight", "today-early", "today-late"]);
  });
});

describe("TodayMeetingsSection and MeetingsPage integration", () => {
  it("shows empty state cleanly when there are no events today", async () => {
    const { TodayMeetingsSection } = await import("./TodayMeetingsSection");
    await act(async () => root.render(<TodayMeetingsSection />));
    await act(async () => {});
    expect(host.querySelector('[data-testid="today-meetings-empty"]')).not.toBeNull();
  });

  it("renders linked recordings, blocks unsafe URLs, fills QuickStart title, and shows calendar badge in MeetingList", async () => {
    mocks.events = [
      {
        kind: "events",
        id: "ev-recorded",
        name: "Afternoon sync",
        relevance: 0,
        start_at: localIso(0, 16, 30),
        end_at: localIso(0, 18, 0),
        url: "https://meetings.example.com/j/123",
        where: "Room 4",
        recordings: [
          { id: "rec-1", name: "Sync part 1", duration: 600, start_at: localIso(0, 17, 29), minutes_version: 1, minutes_state: "ready" },
          { id: "rec-2", name: "Sync part 2", duration: 300, start_at: localIso(0, 17, 45), minutes_state: "pending" },
        ],
      },
      {
        kind: "events",
        id: "ev-unrecorded",
        name: "Design review",
        relevance: 0,
        start_at: localIso(0, 19, 0),
        end_at: localIso(0, 20, 0),
        url: "javascript:alert(1)",
        extra: "https://meetings.example.com/j/456",
      },
      {
        kind: "events",
        id: "ev-tomorrow",
        name: "Tomorrow sync",
        relevance: 0,
        start_at: localIso(1, 10, 0),
      },
    ];
    mocks.recordings = [
      {
        kind: "recordings",
        id: "rec-1",
        name: "Sync part 1",
        recording_kind: "meeting",
        relevance: 0,
        updated: localIso(0, 17, 29),
        start_at: localIso(0, 17, 29),
        end_at: localIso(0, 17, 39),
        meeting_ref: { kind: "events", id: "ev-recorded", name: "Afternoon sync" },
      },
      {
        kind: "recordings",
        id: "rec-adhoc",
        name: "Ad hoc chat",
        recording_kind: "meeting",
        relevance: 0,
        updated: localIso(0, 12, 0),
      },
    ];

    const { MeetingsPage } = await import("./MeetingsPage");
    await act(async () => root.render(<MeetingsPage />));
    await act(async () => {});

    // Today's meetings rendered independently of Labs OnlineMeetings.
    expect(host.querySelector('[data-testid="online-meetings"]')).toBeNull();
    const rows = [...host.querySelectorAll('[data-testid="today-meeting-row"]')];
    expect(rows.map((r) => r.getAttribute("data-event-id"))).toEqual(["ev-recorded", "ev-unrecorded"]);

    // Multiple linked recordings appear and navigate on click.
    const recButtons = [...rows[0].querySelectorAll('[data-testid="today-meeting-recording"]')] as HTMLButtonElement[];
    expect(recButtons).toHaveLength(2);
    expect(recButtons[0].textContent).toContain("recording.meet_minutes_ready");
    expect(recButtons[1].textContent).toContain("recording.meet_minutes_pending");
    await act(async () => recButtons[0].click());
    expect(mocks.navigated).toContain("/kb/recordings/rec-1");

    // Safe join link rendered on recorded event.
    const joinLink = rows[0].querySelector('[data-testid="today-meeting-join"]') as HTMLAnchorElement | null;
    expect(joinLink?.getAttribute("href")).toBe("https://meetings.example.com/j/123");

    // Unsafe javascript: URL is blocked (fail-closed even when extra has a URL).
    const unsafeJoin = rows[1].querySelector('[data-testid="today-meeting-join"]') as HTMLAnchorElement | null;
    expect(unsafeJoin).toBeNull();

    // Unrecorded event offers Record button that fills QuickStart title input.
    const recordBtn = rows[1].querySelector('[data-testid="today-meeting-record"]') as HTMLButtonElement | null;
    expect(recordBtn).not.toBeNull();
    await act(async () => recordBtn!.click());
    const input = host.querySelector('[data-testid="meeting-quick-start"] input') as HTMLInputElement;
    expect(input.value).toBe("Design review");

    // MeetingList renders calendar badge for linked recording and keeps ad-hoc clean.
    const badges = host.querySelectorAll('[data-testid="meeting-recording-calendar-badge"]');
    expect(badges).toHaveLength(1);
    expect(badges[0].textContent).toContain("Afternoon sync");
  });
});
