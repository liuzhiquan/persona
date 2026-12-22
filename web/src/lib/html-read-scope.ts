// Which files beside an HTML page its preview reads when the page's scripts and network are both on (docs/web/web.md
// "HTML preview", spec/fixtures/html-preview-reads; the iPhone's HTMLReadScope keeps the same rule): files below one of
// the roots with no folder or file name below that root starting with a dot, of a kind a web page loads. The roots are
// the page's folder and the conversation's folder; that one only when it is absolute (`~` read against the home
// folder), the computer's home folder is known, and it is neither `/` nor the home folder nor above it. The computer
// checks the same read again with links followed (file/download's `within`, given the roots). Pure;
// html-read-scope.test.ts.

/** The file extensions a page may load, lower case: the iPhone's HTMLPageSite.types. */
export const PAGE_FILE_TYPES: ReadonlySet<string> = new Set([
  "html", "htm", "css", "js", "mjs", "json", "map", "txt", "csv", "tsv", "md", "xml", "wasm",
  "svg", "png", "jpg", "jpeg", "gif", "webp", "avif", "bmp", "ico",
  "woff", "woff2", "ttf", "otf",
  "mp3", "wav", "ogg", "oga", "m4a", "aac", "mp4", "m4v", "webm", "mov",
]);

export interface HtmlReadScope {
  /** Absolute, clean folders, the page's folder first. */
  roots: string[];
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

/** `page`: the page's path on the computer; `cwd`: the conversation's folder; `home`: the computer's home folder. */
export function htmlReadScope(page: string, cwd?: string | null, home?: string | null): HtmlReadScope {
  const roots = [cleanPath(folderOf(expandHome(page, home)))];
  const folder = cwd == null ? null : expandHome(cwd, home);
  if (home && folder?.startsWith("/")) {
    const c = cleanPath(folder);
    const h = cleanPath(home);
    if (c !== "/" && c !== h && !h.startsWith(c + "/") && !roots.includes(c)) roots.push(c);
  }
  return { roots };
}

/** Whether the preview reads `path`, absolute and clean as `resolveRelative` gives it. */
export function readsFile(scope: HtmlReadScope, path: string): boolean {
  const name = path.slice(path.lastIndexOf("/") + 1);
  const dot = name.lastIndexOf(".");
  if (dot <= 0 || !PAGE_FILE_TYPES.has(name.slice(dot + 1).toLowerCase())) return false;
  return scope.roots.some((root) => {
    const prefix = root === "/" ? "/" : root + "/";
    if (!path.startsWith(prefix)) return false;
    const below = path.slice(prefix.length).split("/");
    return below.length > 0 && below.every((seg) => seg !== "" && !seg.startsWith("."));
  });
}
