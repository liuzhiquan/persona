// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vitest";
import { parseDocument } from "./configuration/contract";
import { STAGED_NEW_AGENT_LAB_ID, stagedNewAgentLabsSource } from "./labs-staged-new-agent";
import { STAGED_NEW_AGENT_LAB_KEY, stagedNewAgentLab, writeStagedNewAgentLab } from "./staged-new-agent-lab";

afterEach(() => {
  localStorage.clear();
});

describe("stagedNewAgentLabsSource", () => {
  it("defaults off, toggles on in localStorage, and resets cleanly back to off", async () => {
    const source = stagedNewAgentLabsSource();
    expect(source.key).toBe(`labs:${STAGED_NEW_AGENT_LAB_ID}`);

    const initial = parseDocument(await source.read()).doc;
    expect(initial.values.staged_new_agent).toBe(false);
    expect(stagedNewAgentLab()).toBe(false);

    const enabled = parseDocument(await source.update({
      id: initial.id,
      schema_version: initial.schema_version,
      revision: initial.revision,
      changes: { staged_new_agent: true },
    })).doc;
    expect(enabled.values.staged_new_agent).toBe(true);
    expect(stagedNewAgentLab()).toBe(true);
    expect(localStorage.getItem(STAGED_NEW_AGENT_LAB_KEY)).toBe("1");

    const reset = parseDocument(await source.update({
      id: enabled.id,
      schema_version: enabled.schema_version,
      revision: enabled.revision,
      reset: ["staged_new_agent"],
    })).doc;
    expect(reset.values.staged_new_agent).toBe(false);
    expect(stagedNewAgentLab()).toBe(false);
    expect(localStorage.getItem(STAGED_NEW_AGENT_LAB_KEY)).toBeNull();
  });

  it("reads unknown or missing localStorage values as off", () => {
    localStorage.setItem(STAGED_NEW_AGENT_LAB_KEY, "yes");
    expect(stagedNewAgentLab()).toBe(false);
    expect(writeStagedNewAgentLab(true)).toBe(true);
    expect(stagedNewAgentLab()).toBe(true);
    expect(writeStagedNewAgentLab(false)).toBe(true);
    expect(stagedNewAgentLab()).toBe(false);
  });
});
