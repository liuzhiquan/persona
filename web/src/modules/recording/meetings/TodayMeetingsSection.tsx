// Today's calendar meetings on the Meetings page (independent of Labs OnlineMeetings).
// Reads synced KB events from GET /api/v1/kb/events (with /kb/recordings as fallback) and
// displays bidirectional links between today's local-timezone events and recordings.
import { useEffect, useId, useMemo, useState } from "react";
import { formatDate, t } from "../../../i18n";
import { api } from "../../../lib/api";
import type { KBEntry, KBEventRecording, KBList } from "../../../lib/kb";
import { navigate } from "../../../lib/router";
import { Button, cx, Pill, useNow } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { durationLabel } from "../recording-view";

const TOUCH = "max-sm:min-h-11";

/** Returns a normalized http(s) URL, or null when missing, malformed, or using an unsafe scheme. */
export function safeHttpUrl(raw?: string | null): string | null {
  if (!raw) return null;
  if ([...raw].some((ch) => {
    const code = ch.charCodeAt(0);
    return code <= 0x1f || code === 0x7f;
  })) {
    return null;
  }
  const trimmed = raw.trim();
  if (!trimmed) return null;
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return null;
    if (!parsed.host) return null;
    return parsed.toString();
  } catch {
    return null;
  }
}

function parseIsoMs(iso?: string): number | null {
  if (!iso) return null;
  const ms = Date.parse(iso);
  return Number.isNaN(ms) ? null : ms;
}

function eventStartMs(ev: KBEntry): number | null {
  return parseIsoMs(ev.start_at || ev.updated);
}

function eventEndMs(ev: KBEntry): number | null {
  return parseIsoMs(ev.end_at);
}

/** Filters KB events to those starting on or spanning into the local calendar day of nowMs, sorted chronologically. */
export function todayCalendarEvents(events: KBEntry[], nowMs: number): KBEntry[] {
  const now = new Date(nowMs);
  const dayStart = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  const dayEnd = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1).getTime();
  return events
    .filter((ev) => {
      const start = eventStartMs(ev);
      if (start === null) return false;
      if (start >= dayStart && start < dayEnd) return true;
      const end = eventEndMs(ev);
      return end !== null && end > start && start < dayEnd && end > dayStart;
    })
    .sort((a, b) => {
      const sa = eventStartMs(a) ?? 0;
      const sb = eventStartMs(b) ?? 0;
      if (sa !== sb) return sa - sb;
      const ea = eventEndMs(a) ?? sa;
      const eb = eventEndMs(b) ?? sb;
      if (ea !== eb) return ea - eb;
      return a.name.localeCompare(b.name);
    });
}

/** Collects linked recordings for an event, merging server-attached entries with recording meeting_ref fallbacks. */
export function linkedRecordingsForEvent(event: KBEntry, fallbackRecordings: KBEntry[]): KBEventRecording[] {
  const byId = new Map<string, KBEventRecording>();
  for (const rec of event.recordings ?? []) {
    if (rec?.id) byId.set(rec.id, rec);
  }
  for (const rec of fallbackRecordings) {
    if (rec.meeting_ref?.kind === "events" && rec.meeting_ref.id === event.id && !byId.has(rec.id)) {
      byId.set(rec.id, {
        id: rec.id,
        name: rec.name,
        recording_kind: rec.recording_kind,
        start_at: rec.start_at,
        end_at: rec.end_at,
        duration: rec.duration,
        minutes_version: rec.minutes_version,
        minutes_state: rec.minutes_state,
      });
    }
  }
  return [...byId.values()].sort((a, b) => {
    const sa = parseIsoMs(a.start_at) ?? 0;
    const sb = parseIsoMs(b.start_at) ?? 0;
    if (sa !== sb) return sa - sb;
    return a.id.localeCompare(b.id);
  });
}

/** Formats an event or recording time span in local time (e.g. "16:30–18:00" or "16:30"). */
export function formatEventSpan(startIso?: string, endIso?: string): string {
  const startMs = parseIsoMs(startIso);
  if (startMs === null) return "";
  const fmt = (ms: number) => formatDate(new Date(ms), { hour: "2-digit", minute: "2-digit", hour12: false });
  const startText = fmt(startMs);
  const endMs = parseIsoMs(endIso);
  if (endMs === null || endMs <= startMs) return startText;
  return `${startText}–${fmt(endMs)}`;
}

/** Returns a human-readable location, hiding empty values and the generic "calendar" origin tag. */
export function displayEventWhere(where?: string): string {
  const trimmed = where?.trim() ?? "";
  if (!trimmed || trimmed.toLowerCase() === "calendar") return "";
  return trimmed;
}

function minutesBadgeText(rec: KBEventRecording): { label: string; tone: "green" | "orange" | "outline" } | null {
  if ((rec.minutes_version ?? 0) > 0 || rec.minutes_state === "ready") {
    return { label: t("recording.meet_minutes_ready"), tone: "green" };
  }
  if (rec.minutes_state === "pending") {
    return { label: t("recording.meet_minutes_pending"), tone: "orange" };
  }
  if (rec.minutes_state === "failed") {
    return { label: t("recording.meet_minutes_failed"), tone: "outline" };
  }
  return null;
}

export function TodayMeetingsSection({
  onPrepareRecord,
  refreshKey,
  disabled,
}: {
  onPrepareRecord?: (title: string) => void;
  refreshKey?: string | number;
  disabled?: boolean;
}) {
  const [events, setEvents] = useState<KBEntry[] | null>(null);
  const [recordings, setRecordings] = useState<KBEntry[]>([]);
  const now = useNow(60_000, true);
  const headingId = useId();

  useEffect(() => {
    let live = true;
    const load = () => {
      Promise.all([
        api<KBList>("/kb/events").then((r) => r.items ?? [], () => []),
        api<KBList>("/kb/recordings").then((r) => r.items ?? [], () => []),
      ]).then(([ev, recs]) => {
        if (!live) return;
        setEvents(ev);
        setRecordings(recs);
      });
    };
    load();
    const onVisible = () => {
      if (document.visibilityState === "visible") load();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      live = false;
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [refreshKey]);

  const today = useMemo(() => (events ? todayCalendarEvents(events, now) : []), [events, now]);

  if (!events) return null;

  return (
    <section
      data-testid="today-meetings"
      aria-labelledby={headingId}
      className="flex flex-col gap-2.5 rounded-card bg-surface p-4 shadow-card"
    >
      <header className="flex min-w-0 items-center gap-2">
        <Icon name="calendar" size={16} className="shrink-0 text-ink-2" />
        <h2 id={headingId} className="text-card-title font-semibold text-ink">
          {t("recording.meet_today_title")}
        </h2>
      </header>
      {today.length === 0 ? (
        <p data-testid="today-meetings-empty" className="text-meta text-ink-3">
          {t("recording.meet_today_empty")}
        </p>
      ) : (
        <div className="flex flex-col gap-2">
          {today.map((ev) => (
            <TodayMeetingRow
              key={ev.id}
              event={ev}
              linked={linkedRecordingsForEvent(ev, recordings)}
              now={now}
              disabled={disabled}
              onPrepareRecord={onPrepareRecord}
            />
          ))}
        </div>
      )}
    </section>
  );
}

function TodayMeetingRow({
  event,
  linked,
  now,
  disabled,
  onPrepareRecord,
}: {
  event: KBEntry;
  linked: KBEventRecording[];
  now: number;
  disabled?: boolean;
  onPrepareRecord?: (title: string) => void;
}) {
  const start = eventStartMs(event);
  const end = eventEndMs(event);
  const inProgress = start !== null && end !== null && now >= start && now < end;
  const span = formatEventSpan(event.start_at || event.updated, event.end_at);
  const title = event.name.trim() || t("recording.meet_today_untitled");
  const where = displayEventWhere(event.where);
  const note = event.one_line?.trim() ?? "";
  const joinUrl = safeHttpUrl(event.url || event.extra);

  return (
    <article
      data-testid="today-meeting-row"
      data-event-id={event.id}
      className={cx(
        "flex flex-col gap-2 rounded-control p-3",
        inProgress ? "bg-accent-tint/60" : "bg-field",
      )}
    >
      <div className="flex min-w-0 items-start justify-between gap-2">
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            {span && <span className="shrink-0 text-label font-medium text-ink-2 tabular-nums">{span}</span>}
            {inProgress && (
              <Pill size="sm" tone="accent" data-testid="today-meeting-now">
                {t("recording.meet_today_now")}
              </Pill>
            )}
            {linked.length > 0 && (
              <Pill size="sm" tone="outline">
                {t("recording.meet_today_recorded")}
              </Pill>
            )}
          </div>
          <p className="mt-0.5 truncate text-meta font-semibold text-ink">{title}</p>
          {(where || note) && (
            <p className="mt-0.5 truncate text-label text-ink-3">
              {[where, note].filter(Boolean).join(" · ")}
            </p>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          {joinUrl && (
            <a
              href={joinUrl}
              target="_blank"
              rel="noopener noreferrer"
              data-testid="today-meeting-join"
              className={cx(
                "inline-flex items-center gap-1 rounded-control bg-surface px-2.5 py-1.5 text-label font-medium text-ink shadow-hairline hover:bg-hover",
                TOUCH,
              )}
            >
              <Icon name="external" size={13} className="shrink-0 text-ink-2" />
              <span>{t("recording.meet_today_join")}</span>
            </a>
          )}
          {linked.length === 0 && onPrepareRecord && (
            <Button
              tone="secondary"
              size="sm"
              icon="mic"
              testId="today-meeting-record"
              disabled={disabled}
              className={TOUCH}
              onClick={() => onPrepareRecord(event.name.trim() || title)}
            >
              {t("recording.meet_today_record")}
            </Button>
          )}
        </div>
      </div>
      {linked.length > 0 && (
        <div className="flex flex-col gap-1">
          {linked.map((rec) => {
            const badge = minutesBadgeText(rec);
            const recSpan = formatEventSpan(rec.start_at, rec.end_at);
            const length = rec.duration && rec.duration > 0 ? durationLabel(rec.duration) : "";
            return (
              <button
                key={rec.id}
                type="button"
                data-testid="today-meeting-recording"
                data-recording-id={rec.id}
                onClick={() => navigate(`/kb/recordings/${rec.id}`)}
                className={cx(
                  "flex min-w-0 items-center gap-2 rounded-control bg-surface px-2.5 py-1.5 text-left shadow-hairline hover:bg-hover",
                  TOUCH,
                )}
              >
                <Icon name="mic" size={13} className="shrink-0 text-ink-2" />
                <span className="min-w-0 flex-1 truncate text-label font-medium text-ink">{rec.name}</span>
                {(recSpan || length) && (
                  <span className="shrink-0 text-label text-ink-3 tabular-nums">
                    {[recSpan, length].filter(Boolean).join(" · ")}
                  </span>
                )}
                {badge && (
                  <Pill size="sm" tone={badge.tone}>
                    {badge.label}
                  </Pill>
                )}
                <Icon name="chevronRight" size={12} stroke={2.2} className="shrink-0 text-ink-3" />
              </button>
            );
          })}
        </div>
      )}
    </article>
  );
}

/** Compact calendar/meeting link badge rendered inside historical MeetingList rows. */
export function RecordingCalendarBadge({ entry }: { entry: KBEntry }) {
  const ref = entry.meeting_ref;
  if (!ref) return null;
  const refName = ref.name?.trim() ?? "";
  const sameName = refName !== "" && refName === entry.name.trim();
  const timeSpan = formatEventSpan(entry.start_at, entry.end_at);
  const label = !sameName && refName
    ? refName
    : timeSpan
      ? t("recording.meet_linked_event_time", { time: timeSpan })
      : t("recording.meet_linked_event");
  return (
    <span
      data-testid="meeting-recording-calendar-badge"
      title={refName || label}
      className="inline-flex max-w-44 shrink-0 items-center gap-1 rounded-full bg-field px-2 py-0.5 text-label text-ink-2"
    >
      <Icon name="calendar" size={11} className="shrink-0 text-ink-3" />
      <span className="truncate tabular-nums">{label}</span>
    </span>
  );
}
