import { t } from "../../i18n";
import type { CatalogItem } from "../../lib/extension-market";
import { Button, cx, Pill } from "../../ui/atoms";
import { ExtensionLogo } from "../../ui/ExtensionLogo";

export interface StarterPackCardProps {
  pack: CatalogItem;
  compact?: boolean;
  onPreview: () => void;
  onDismiss: () => void;
}

/**
 * Quiet, single-CTA starter collection card shown on Full-edition setups when the official signed
 * `essentials-pack` is available and not yet installed. Follows Quiet Surfaces tokens with desktop
 * single-row layout and mobile stacking with >= 44px touch targets.
 */
export function StarterPackCard({ pack, compact = false, onPreview, onDismiss }: StarterPackCardProps) {
  const memberCount = typeof pack.pack_member_count === "number" && pack.pack_member_count > 0
    ? pack.pack_member_count
    : null;
  const description = pack.description?.trim() || t("settings-extensionmarket.starter_pack_desc");

  return (
    <section
      data-testid="starter-pack-card"
      data-starter-pack-id={pack.id}
      data-starter-pack-compact={compact ? "1" : undefined}
      aria-label={pack.name}
      className={cx(
        "mb-4 flex flex-col gap-3 rounded-card bg-surface shadow-card sm:flex-row sm:items-center",
        compact ? "px-4 py-3" : "px-4 py-3.5",
      )}
    >
      <div className="flex min-w-0 flex-1 items-start gap-3 sm:items-center">
        <ExtensionLogo
          url={pack.icon_url}
          manager=""
          iconSize={compact ? 16 : 18}
          className={cx(
            "flex shrink-0 items-center justify-center rounded-control bg-accent-tint text-accent-ink",
            compact ? "size-9" : "size-10",
          )}
        />
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            <h3 className="truncate text-meta font-semibold text-ink">{pack.name}</h3>
            <Pill size="sm" tone="accent">
              {t("settings-extensionmarket.starter_pack_badge")}
            </Pill>
            {memberCount !== null && (
              <Pill size="sm">
                {t("settings-extensionmarket.starter_pack_count", { count: memberCount })}
              </Pill>
            )}
          </div>
          <p className={cx("mt-0.5 text-label leading-relaxed text-ink-2", compact && "line-clamp-2")}>
            {description}
          </p>
        </div>
      </div>
      <div className="flex shrink-0 flex-wrap items-center justify-end gap-2 sm:flex-nowrap">
        <Button
          tone="quiet"
          testId="starter-pack-dismiss"
          onClick={onDismiss}
          className="touch-hit whitespace-nowrap max-sm:min-h-11 pointer-coarse:min-h-11"
        >
          {t("settings-extensionmarket.starter_pack_dismiss")}
        </Button>
        <Button
          tone="primary"
          icon="download"
          testId="starter-pack-preview"
          onClick={onPreview}
          className="touch-hit whitespace-nowrap max-sm:min-h-11 pointer-coarse:min-h-11"
        >
          {t("settings-extensionmarket.starter_pack_preview")}
        </Button>
      </div>
    </section>
  );
}
