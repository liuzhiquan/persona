// Compact recent setups grid displayed beneath the empty-state heading on /agents/new.
// Clicking fills computer, folder, launcher, model, mode, and effort without auto-starting.
import type { ReactNode } from "react";
import { t } from "../../i18n";
import { baseName, shortPath } from "../../lib/format";
import { permissionModeLook, permissionModeToneClass } from "../../lib/header-mode";
import { namedLauncher, providerIdNote, providerTitle, type Named } from "../../lib/provider-names";
import { setupKey, type RecentCard, type RecentSetup } from "../../lib/recent-setups";
import { BYPASS_MODE, effortTitle, modeTitle } from "../../lib/session-actions";
import type { Machine } from "../../lib/types";
import { cx, IconButton, Menu, useMenu } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { AGENTS_LAUNCH_RECENT_SETUPS } from "./launch-bar-layout";

export interface RecentSetupsGridProps {
  cards: RecentCard[];
  machines: Machine[];
  names: Named[];
  picked: string;
  onPick: (card: RecentCard) => void;
  onForget: (setup: RecentSetup) => void;
  onClear: () => void;
}

export function RecentSetupsGrid({
  cards,
  machines,
  names,
  picked,
  onPick,
  onForget,
  onClear,
}: RecentSetupsGridProps) {
  const menu = useMenu();
  const folder = (s: RecentSetup) => (s.cwd ? baseName(shortPath(s.cwd)) : t("newagent.temporary_session"));
  const title = (s: RecentSetup) => `${folder(s)} · ${machines.find((m) => m.id === s.machine)?.name ?? s.machine}`;

  return (
    <div data-testid="recent-setups" data-ui-placement={AGENTS_LAUNCH_RECENT_SETUPS} className="composing w-full">
      <div className="mb-2 flex items-center justify-between gap-2 px-0.5">
        <span className="text-label font-medium text-ink-3">{t("newagent.recent_setups")}</span>
        <IconButton
          icon="more"
          size={24}
          iconSize={14}
          label={t("newagent.recent_options")}
          onClick={menu.open}
          active={Boolean(menu.anchor)}
        />
        {menu.anchor && (
          <Menu
            anchor={menu.anchor}
            onClose={menu.close}
            align="right"
            width={232}
            items={[
              {
                key: "remove",
                label: t("newagent.recent_remove"),
                icon: "x",
                onSelect: () => {},
                children: cards.map((c) => ({
                  key: setupKey(c.setup),
                  label: title(c.setup),
                  onSelect: () => onForget(c.setup),
                })),
              },
              {
                key: "clear",
                label: t("newagent.recent_clear"),
                icon: "trash",
                danger: true,
                divider: true,
                onSelect: onClear,
              },
            ]}
          />
        )}
      </div>
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
        {cards.map((c) => {
          const s = c.setup;
          const on = picked === setupKey(s);
          const claude = s.agent_type === "claude";
          const bypassLook = permissionModeLook(BYPASS_MODE);
          const runsOn = s.launcher ? namedLauncher(s.launcher, names) : null;
          const runsId = runsOn ? providerIdNote(runsOn) : "";
          const parts: ReactNode[] = [
            runsOn ? <span key="l" className={cx(!runsId && "font-mono")}>{providerTitle(runsOn)}</span> : t("newagent.follow_model_settings"),
            s.model && <span key="m" className="font-mono">{s.model}</span>,
            claude && s.mode && (s.mode === BYPASS_MODE
              ? (
                  <span key="p" className={cx("inline-flex items-center gap-0.5 font-medium", permissionModeToneClass(bypassLook.tone))}>
                    <Icon name={bypassLook.icon} size={11} className="shrink-0" />
                    {modeTitle(s.mode)}
                  </span>
                )
              : modeTitle(s.mode)),
            claude && s.effort && effortTitle(s.effort),
            !c.online && t("machines.offline"),
          ].filter(Boolean);

          return (
            <button
              key={setupKey(s)}
              type="button"
              data-recent-setup
              data-bypass={(claude && s.mode === BYPASS_MODE) || undefined}
              aria-pressed={on}
              disabled={!c.online}
              title={[shortPath(s.cwd), runsId].filter(Boolean).join("\n")}
              onClick={() => onPick(c)}
              className={cx(
                "card-interactive flex min-w-0 flex-col gap-1 rounded-card border px-3 py-2.5 text-left transition-colors duration-150 disabled:opacity-45",
                on
                  ? "border-accent bg-accent-tint"
                  : "border-line bg-surface enabled:hover:border-line-strong enabled:hover:bg-hover",
              )}
            >
              <span className="flex min-w-0 items-baseline gap-1 text-meta leading-snug">
                <span className={cx("min-w-0 shrink truncate font-medium", on ? "text-accent-ink" : "text-ink")}>
                  {folder(s)}
                </span>
                <span className="shrink-0 text-ink-3">·</span>
                <span className="min-w-0 shrink-[2] truncate text-ink-2">
                  {machines.find((m) => m.id === s.machine)?.name ?? s.machine}
                </span>
              </span>
              <span className="line-clamp-2 text-submeta leading-snug text-ink-3">
                {parts.map((p, i) => (
                  <span key={i}>
                    {i > 0 && " · "}
                    {p}
                  </span>
                ))}
              </span>
            </button>
          );
        })}
      </div>
    </div>
  );
}
