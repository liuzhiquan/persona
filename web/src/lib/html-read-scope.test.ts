import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import { resolveRelative } from "./html-preview";
import { expandHome, folderOf, htmlReadScope, PAGE_FILE_TYPES, readsFile } from "./html-read-scope";

interface Case {
  name: string;
  input: { page: string; cwd: string | null; home: string | null; ref: string; dir?: string };
  expected: { roots: { folder: string; subfolders: boolean }[]; path: string; read: boolean };
}

const fixture = JSON.parse(
  readFileSync(resolve(import.meta.dirname, "../../../spec/fixtures/html-preview-reads/reads.json"), "utf8"),
) as { types: string[]; cases: Case[] };

describe("shared spec/fixtures/html-preview-reads/reads.json", () => {
  it("uses the shared list of page file types", () => {
    expect([...PAGE_FILE_TYPES].sort()).toEqual([...fixture.types].sort());
  });

  it.each(fixture.cases.map((c) => [c.name, c] as const))("%s", (_, c) => {
    const scope = htmlReadScope(c.input.page, c.input.cwd, c.input.home);
    const path = resolveRelative(c.input.dir ?? folderOf(expandHome(c.input.page, c.input.home)), c.input.ref);
    expect(scope.roots).toEqual(c.expected.roots);
    expect(path).toBe(c.expected.path);
    expect(readsFile(scope, path)).toBe(c.expected.read);
  });
});
