// Which files beside an HTML page its preview reads when the page's scripts and network are both on (docs/web/web.md
// "HTML preview", spec/fixtures/html-preview-reads; the iPhone's HTMLReadScope keeps the same rule): files below one of
// the roots with no folder or file name below that root starting with a dot, of a kind a web page loads. The roots are
// the page's folder and the conversation's folder. The page's folder reaches only the files directly in it when it is
// `/`, the home folder or above it. The conversation's folder counts only when it is absolute (`~` read against the
// home folder), the computer's home folder is known, and it is none of those. The computer checks the same read again
// with links followed (file/download's `within`, given the roots' folders). Pure; html-read-scope.test.ts.

/** The file extensions a page may load, lower case: the iPhone's HTMLPageSite.types. */
export const PAGE_FILE_TYPES: ReadonlySet<string> = new Set([
  "html", "htm", "css", "js", "mjs", "json", "map", "txt", "csv", "tsv", "md", "xml", "wasm",
  "svg", "png", "jpg", "jpeg", "gif", "webp", "avif", "bmp", "ico",
  "woff", "woff2", "ttf", "otf",
  "mp3", "wav", "ogg", "oga", "m4a", "aac", "mp4", "m4v", "webm", "mov",
]);

/** A folder the page may read in, absolute and clean, and whether its subfolders too. */
export interface HtmlReadRoot {
  folder: string;
  subfolders: boolean;
}

export interface HtmlReadScope {
  /** The page's folder first. */
  roots: HtmlReadRoot[];
}

/** An absolute path with its `.` and `..` worked out and no empty or trailing segments. */
function cleanPath(path: string): string {
  const parts: string[] = [];
  for (const seg of path.split("/")) {
    if (seg === "" || seg === ".") continue;
    if (seg === "..") parts.pop();
    else parts.push(seg);
  }
  return "/" + parts.join("/");
}

/** `path` with a leading `~` written as `home`. */
export function expandHome(path: string, home?: string | null): string {
  return home && (path === "~" || path.startsWith("~/")) ? home + path.slice(1) : path;
}

/** The folder a path is in ("" for a bare name). */
export function folderOf(path: string): string {
  const cut = path.lastIndexOf("/");
  return cut < 0 ? "" : path.slice(0, cut);
}

/** `/`, the home folder or a folder above it (only `/` when the home folder is unknown). */
function wide(folder: string, home?: string | null): boolean {
  if (folder === "/") return true;
  if (!home) return false;
  const h = cleanPath(home);
  return folder === h || h.startsWith(folder + "/");
}

/** `page`: the page's path on the computer; `cwd`: the conversation's folder; `home`: the computer's home folder. */
export function htmlReadScope(page: string, cwd?: string | null, home?: string | null): HtmlReadScope {
  const pageFolder = cleanPath(folderOf(expandHome(page, home)));
  const roots: HtmlReadRoot[] = [{ folder: pageFolder, subfolders: !wide(pageFolder, home) }];
  const folder = cwd == null ? null : expandHome(cwd, home);
  if (home && folder?.startsWith("/")) {
    const c = cleanPath(folder);
    if (!wide(c, home) && c !== pageFolder) roots.push({ folder: c, subfolders: true });
  }
  return { roots };
}

/** Whether the preview reads `path`, absolute and clean as `resolveRelative` gives it. */
export function readsFile(scope: HtmlReadScope, path: string): boolean {
  const name = path.slice(path.lastIndexOf("/") + 1);
  const dot = name.lastIndexOf(".");
  if (dot <= 0 || !PAGE_FILE_TYPES.has(name.slice(dot + 1).toLowerCase())) return false;
  return scope.roots.some((root) => {
    const prefix = root.folder === "/" ? "/" : root.folder + "/";
    if (!path.startsWith(prefix)) return false;
    const below = path.slice(prefix.length).split("/");
    if (!root.subfolders && below.length !== 1) return false;
    return below.length > 0 && below.every((seg) => seg !== "" && !seg.startsWith("."));
  });
}
