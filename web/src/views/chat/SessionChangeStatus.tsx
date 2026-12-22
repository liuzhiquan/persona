import { t } from "../../i18n";
import { assistantModelHost, assistantPillView, assistantSetup, canonicalLauncher, findAssistantLauncher } from "../../lib/assistant-models";
import { executionMachineId } from "../../lib/mesh";
import { assistantLaunchers, modelLabel, modelList, pillView, useModelLists } from "../../lib/session-models";
import { sessionLauncher } from "../../lib/model-switch";
import { BYPASS_MODE, effortTitle, listedModesOf, modeTitle, nativeCodexModes, sessionModeOption } from "../../lib/session-actions";
import type { Session } from "../../lib/types";
import { cx } from "../../ui/atoms";
import { permissionStatus } from "./PermissionPicker";

// Read the pill's catalog, so an alias of the same model does not create a permanent pending notice.
function conversationChange(s: Session): string {
  if (!s.assistant || !s.model_pick || !(s.requested_model || s.model) || (s.agent !== "claude" && s.agent !== "codex")) return "";
  const mid = executionMachineId(s);
  const chat = { session: s, kept: true, isMain: false };
  const { info } = assistantLaunchers(mid);
  const setup = assistantSetup(chat, info);
  const launcher = findAssistantLauncher(info, setup.provider)?.name ?? canonicalLauncher(setup.provider);
  const list = (name: string) => modelList(mid, name, "assistant", assistantModelHost(s, name));
  const current = pillView(s, list(sessionLauncher(s)));
  const next = assistantPillView(chat, setup, info, list(launcher));
  if (current.model === next.model && current.effort === next.effort && current.engine === next.engine) return "";
  const describe = (p: typeof current) => [p.model || t("chat-modelpill.default_model"), effortTitle(p.effort)].filter(Boolean).join(" · ");
  return t("chat-modelpill.current_and_next", { current: describe(current), next: describe(next) });
}

export function SessionChangeStatus({ session: s }: { session: Session }) {
  useModelLists();
  const listed = listedModesOf(s);
  const actual = listed && s.permission_mode ? sessionModeOption(s.permission_mode, s).title : s.permission_mode ? modeTitle(s.permission_mode) : t("chat-sessiondialogs.permission_unknown");
  const permission = s.bypass_pending ? t("chat-sessiondialogs.bypass_pending") : permissionStatus(s, actual);
  const model = s.pending_model;
  const effort = s.pending_effort;
  const failed = Boolean(s.permission_change_failed || model?.error || s.effort_change_failed);
  const name = (id?: string) => id && id !== "default" ? modelLabel(id) : t("chat-modelpill.default_model");
  const current = name(s.requested_model ?? s.model);
  const notice = model?.error ? t("chat-modelpanel.queued_failed", { model: name(model.model), current })
    : effort && s.effort_change_failed ? t("chat-modelpanel.effort_failed", { effort: effortTitle(effort) })
    : model || effort ? t(nativeCodexModes(s) ? "chat-modelpill.current_and_next" : "chat-modelpill.current_and_queued", {
      current: [current, effortTitle(s.effort)].filter(Boolean).join(" · "),
      next: [model && name(model.model), effortTitle(model?.effort || effort)].filter(Boolean).join(" · "),
    }) : conversationChange(s);
  const unavailable = nativeCodexModes(s) && !listed && t("chat-sessiondialogs.permission_unavailable");
  if (!permission && !notice && !unavailable) return null;
  return <div role="status" data-session-change className={cx("px-2 py-1 text-xs break-words whitespace-pre-line", failed || s.permission_mode === BYPASS_MODE ? "text-red" : "text-ink-2")}>
    {[permission, unavailable, notice].filter(Boolean).join("\n")}
  </div>;
}
