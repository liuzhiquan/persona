import { useEffect, useState, type MouseEvent } from "react";
import { t } from "../../i18n";
import { ASSISTANT_MODEL_PICK_FEATURE, assistantModelHost, mainChatAgentMismatch, type MainChatAgentMismatch } from "../../lib/assistant-models";
import { requestModelPicker } from "../../lib/model-switch";
import { launcherTitle } from "../../lib/provider-titles";
import { executionMachineId } from "../../lib/mesh";
import { assistantCatalogScope, assistantLaunchers, readAssistantLaunchers, readModels, useModelLists } from "../../lib/session-models";
import { hubHas, useStore } from "../../lib/store";
import type { Session } from "../../lib/types";
import { Button, IconButton } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { lazyOverlay } from "../LazyOverlay";
import { assistantPickerKey } from "../chat/ModelPill";

const AssistantModelPanel = lazyOverlay(() => import("../chat/AssistantModelPanel").then((m) => m.AssistantModelPanel));

const DISMISS_KEY_PREFIX = "persona.agent-notice.dismissed.";

function dismissStorageKey(session: Session): string {
  return `${DISMISS_KEY_PREFIX}${session.machine_id}/${session.session_id}`;
}

function readDismissedSignature(key: string): string | null {
  try {
    return typeof localStorage !== "undefined" ? localStorage.getItem(key) : null;
  } catch {
    return null;
  }
}

function writeDismissedSignature(key: string, sig: string): void {
  try {
    if (typeof localStorage !== "undefined") localStorage.setItem(key, sig);
  } catch {
    // Storage may be unavailable in restricted contexts; in-memory dismissal still applies.
  }
}

/** A direction changes engines through its own model picker. A new segment would keep the same engine. */
export function MainChatAgentNotice({ session, isMain, onNewMain }: { session: Session; isMain: boolean; onNewMain?: () => void }) {
  const assistant = useStore((s) => s.assistant);
  const kept = useStore((s) => hubHas(s.features, ASSISTANT_MODEL_PICK_FEATURE));
  const mid = executionMachineId(session);
  useModelLists();
  const scope = assistantCatalogScope();
  const { info } = assistantLaunchers(mid);
  // Share the pill's catalog even when the notice loads after the first answer. The pill refreshes launchers on
  // session revisions and panel opens, and the shared model lists refresh availability on launcher_health.
  useEffect(() => {
    if (mid && scope) void readAssistantLaunchers(mid);
  }, [mid, scope]);
  const chat = { session, isMain, followsDefault: true, kept, config: assistant?.launcher };
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  // A tentative pick can still turn into a switch confirmation after the server replies.
  const [pendingMismatch, setPendingMismatch] = useState<MainChatAgentMismatch>();
  const mismatch = mainChatAgentMismatch(chat, info) ?? (anchor && !isMain ? pendingMismatch : undefined);
  const canRecover = !isMain && Boolean(mismatch);
  useEffect(() => setAnchor(null), [canRecover, scope, mid, session.machine_id, session.session_id]);
  const storageKey = dismissStorageKey(session);
  const [dismissedSig, setDismissedSig] = useState<string | null>(() => readDismissedSignature(storageKey));
  useEffect(() => {
    setDismissedSig(readDismissedSignature(storageKey));
  }, [storageKey]);
  if (!mismatch) return null;
  const sig = `${mismatch.actualLauncher}->${mismatch.configuredLauncher}`;
  if (!anchor && dismissedSig === sig) return null;
  const dismiss = () => {
    setAnchor(null);
    setDismissedSig(sig);
    writeDismissedSignature(storageKey, sig);
  };
  const named = (launcher: string) => launcherTitle(launcher, info?.launchers);
  const recover = isMain ? onNewMain : (event: MouseEvent<HTMLElement>) => {
    // A hidden control or a closed + menu has no mounted picker to answer the request.
    if (requestModelPicker(assistantPickerKey(session.machine_id, session.session_id))) return;
    setAnchor(event.currentTarget);
    for (const { name } of info?.launchers ?? []) {
      void readModels(mid, name, { purpose: "assistant", again: true, host: assistantModelHost(session, name) });
    }
  };
  const names = { configured: named(mismatch.configuredLauncher), actual: named(mismatch.actualLauncher) };
  return (
    <div data-main-chat-agent-notice role="status" className="flex min-h-9 items-center gap-2 rounded-[12px] bg-surface px-3 py-1.5 text-xs text-ink-2 shadow-card">
      <Icon name="info" size={13} className="shrink-0 text-ink-3" />
      <span className="min-w-0 flex-1 break-words">
        {isMain ? t("assistant-mainagentnotice.main_other_kind", names) : t("assistant-mainagentnotice.direction_other_kind", names)}
      </span>
      {recover && <Button tone="quiet" className="touch-hit shrink-0" onClick={recover}>
        {isMain ? t("assistant-assistantchat.new_main_ellipsis") : t("lib-readiness.turn_upstream_invalid_argument_switch")}
      </Button>}
      <IconButton
        icon="x"
        label={t("ui-atoms.close")}
        size={24}
        iconSize={13}
        className="-mr-1 shrink-0 text-ink-3 hover:text-ink"
        onClick={dismiss}
      />
      {canRecover && anchor && (
        <AssistantModelPanel chat={chat} mid={mid} anchor={anchor} onClose={() => setAnchor(null)}
          onSavingPick={(saving) => setPendingMismatch(saving ? mismatch : undefined)} />
      )}
    </div>
  );
}
