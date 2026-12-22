// "⚙ Summary rules" (#38708): the owner's own instructions for the outline's automatic summary, as the global default
// or for one direction. A direction without its own rules inherits the global ones; Reset drops a scope's own rules.
// The manager renders the full prompt the extractor would use; items the owner added or edited are never rewritten.
import { useEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { DisclosureSection } from "../../ui/DisclosureSection";
import { OUTLINE_GLOBAL_SCOPE, type OutlineClient, type OutlinePromptConfig } from "../../lib/overview-outline";

export interface OutlineRulesProps {
  client: OutlineClient;
  /** The manager whose outline the rules are for; left out, the switcher's pick. */
  manager?: string;
  /** The direction the outline shows ("" the main conversation); undefined when it shows every direction. */
  direction?: string;
  /** Directions offered for their own rules when the outline shows every direction. */
  directions?: readonly { id: string; label: string }[];
  onDone: () => void;
}

export function OutlineRules({ client, manager, direction, directions = [], onDone }: OutlineRulesProps) {
  const scopes = [{ id: OUTLINE_GLOBAL_SCOPE, label: t("direction-outline.rules_global") }];
  if (direction) scopes.push({ id: direction, label: t("direction-outline.rules_this_direction") });
  for (const d of directions) if (d.id && d.id !== direction) scopes.push({ id: d.id, label: d.label });

  // The scope picked, with the manager it was picked under. Another manager's directions are not this one's: after a
  // switch of manager, or when the directions offered no longer hold the scope picked, the rules shown (read and
  // saved) are the global ones, decided in this render, so no read or write ever names the old manager's direction.
  const [picked, setPicked] = useState({ manager, scope: direction !== undefined && direction !== "" ? direction : OUTLINE_GLOBAL_SCOPE });
  const scope = picked.manager === manager && scopes.some((s) => s.id === picked.scope) ? picked.scope : OUTLINE_GLOBAL_SCOPE;
  const setScope = (next: string) => setPicked({ manager, scope: next });
  // and it stays reset: the old scope does not come back when a later list names a direction of that id again
  useEffect(() => {
    if (picked.manager !== manager || picked.scope !== scope) setPicked({ manager, scope });
  }, [picked, manager, scope]);
  const [config, setConfig] = useState<OutlinePromptConfig | null>(null);
  const [draft, setDraft] = useState("");
  const [subject, setSubject] = useState(true);
  const [state, setState] = useState<"idle" | "saving" | "saved" | "failed">("idle");
  const seq = useRef(0);

  const show = (c: OutlinePromptConfig) => {
    setConfig(c);
    setDraft(c.customInstructions);
    setSubject(c.requireExplicitSubject);
  };

  // Every read and write of a scope takes a number; an answer for an older one (another scope or manager since) is
  // dropped, so it never fills the form of the scope now shown.
  useEffect(() => {
    const mine = ++seq.current;
    setConfig(null);
    setState("idle");
    client.prompt(scope, manager).then((c) => mine === seq.current && show(c), () => mine === seq.current && setState("failed"));
  }, [client, scope, manager]);

  const write = async (work: () => Promise<OutlinePromptConfig>) => {
    const mine = ++seq.current;
    setState("saving");
    try {
      const c = await work();
      if (mine !== seq.current) return;
      show(c);
      setState("saved");
    } catch {
      if (mine === seq.current) setState("failed");
    }
  };
  const saving = state === "saving";

  return (
    <div data-outline-rules="" className="flex flex-col gap-2 rounded-control bg-inset p-2.5">
      <div className="flex flex-wrap items-center gap-2">
        <label className="flex items-center gap-1.5 text-submeta text-ink-2">
          {t("direction-outline.rules_scope")}
          <select value={scope} disabled={saving} onChange={(e) => setScope(e.target.value)} className="rounded-control bg-field px-1.5 py-0.5 text-submeta text-ink">
            {scopes.map((s) => <option key={s.id} value={s.id}>{s.label}</option>)}
          </select>
        </label>
        {config?.inherited && (
          <span className="text-submeta text-ink-3">
            {t(config.inheritedFrom === OUTLINE_GLOBAL_SCOPE ? "direction-outline.rules_inherits_global" : "direction-outline.rules_inherits_default")}
          </span>
        )}
      </div>
      <textarea value={draft} onChange={(e) => setDraft(e.target.value)} rows={5} disabled={!config} aria-label={t("direction-outline.rules_instructions")}
        placeholder={t("direction-outline.rules_placeholder")}
        className="w-full resize-y rounded-control bg-field px-2 py-1.5 text-submeta text-ink outline-none" />
      <label className="flex items-center gap-1.5 text-submeta text-ink-2">
        <input type="checkbox" checked={subject} onChange={(e) => setSubject(e.target.checked)} disabled={!config} />
        {t("direction-outline.rules_subject")}
      </label>
      <p className="text-submeta text-ink-3">{t("direction-outline.rules_locked_note")}</p>
      {config?.effectivePrompt && (
        <DisclosureSection header={<span className="text-submeta text-ink-3">{t("direction-outline.rules_effective")}</span>} lazy>
          <pre className="mt-1 max-h-48 overflow-auto whitespace-pre-wrap rounded-control bg-field p-2 text-submeta text-ink-2">{config.effectivePrompt}</pre>
        </DisclosureSection>
      )}
      <div className="flex items-center gap-2">
        <button type="button" disabled={!config || saving} onClick={() => void write(() => client.putPrompt(scope, draft, subject, manager))}
          className="rounded-control bg-accent px-2 py-0.5 text-submeta text-white disabled:opacity-60">
          {t("direction-outline.rules_save")}
        </button>
        <button type="button" disabled={!config || config.inherited || saving} onClick={() => void write(() => client.resetPrompt(scope, manager))}
          className="rounded-control px-2 py-0.5 text-submeta text-ink-2 hover:bg-hover disabled:opacity-60">
          {t("direction-outline.rules_reset")}
        </button>
        <button type="button" onClick={onDone} className="rounded-control px-2 py-0.5 text-submeta text-ink-3 hover:bg-hover">{t("direction-outline.rules_close")}</button>
        <span role="status" className="text-submeta text-ink-3">
          {state === "saved" ? t("direction-outline.rules_saved") : state === "failed" ? t("direction-outline.rules_failed") : ""}
        </span>
      </div>
    </div>
  );
}
