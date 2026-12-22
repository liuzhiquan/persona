import Foundation

/// Which files beside an .html page its preview reads when the page's scripts and network are both on (docs/apple/ios.md
/// 「File viewer」, spec/fixtures/html-preview-reads): files below one of `roots` with no folder or file name below that
/// root starting with a dot, of a kind a web page loads (`HTMLPageSite.types`). The roots are the page's folder and the
/// conversation's folder. The page's folder reaches only the files directly in it when it is `/`, the home folder or
/// above it. The conversation's folder counts only when it is absolute (`~` read against the home folder), the
/// computer's home folder is known, and it is none of those. The computer checks the same read again with links
/// followed (`file/download`'s `within`, given `folders`).
public nonisolated struct HTMLReadScope: Sendable, Equatable {
    /// A folder the page may read in, absolute and clean, and whether its subfolders too.
    public struct Root: Sendable, Equatable {
        public let folder: String
        public let subfolders: Bool
    }

    /// The page's folder first.
    public let roots: [Root]

    /// The roots' folders, for `within`.
    public var folders: [String] { roots.map(\.folder) }

    /// `page`: the page's path on the computer; `cwd`: the conversation's folder; `home`: the computer's home folder.
    public init(page: String, cwd: String?, home: String?) {
        let pageFolder = Self.clean(((Self.expand(page, home) ?? page) as NSString).deletingLastPathComponent)
        var roots = [Root(folder: pageFolder, subfolders: !Self.wide(pageFolder, home))]
        if let home, let folder = Self.expand(cwd, home), folder.hasPrefix("/") {
            let c = Self.clean(folder)
            if !Self.wide(c, home), c != pageFolder { roots.append(Root(folder: c, subfolders: true)) }
        }
        self.roots = roots
    }

    /// Whether the preview reads `path`, absolute and clean as `HTMLResources.resolve` gives it.
    public func reads(_ path: String) -> Bool {
        guard HTMLPageSite.types.contains((path as NSString).pathExtension.lowercased()) else { return false }
        return roots.contains { root in
            let prefix = root.folder == "/" ? "/" : root.folder + "/"
            guard path.hasPrefix(prefix) else { return false }
            let below = path.dropFirst(prefix.count).split(separator: "/", omittingEmptySubsequences: false)
            guard root.subfolders || below.count == 1 else { return false }
            return !below.isEmpty && below.allSatisfy { !$0.isEmpty && !$0.hasPrefix(".") }
        }
    }

    /// `/`, the home folder or a folder above it (only `/` when the home folder is unknown).
    static func wide(_ folder: String, _ home: String?) -> Bool {
        if folder == "/" { return true }
        guard let home else { return false }
        let h = clean(home)
        return folder == h || h.hasPrefix(folder + "/")
    }

    /// `path` with a leading `~` written as `home`.
    static func expand(_ path: String?, _ home: String?) -> String? {
        guard let path, let home, path == "~" || path.hasPrefix("~/") else { return path }
        return home + path.dropFirst()
    }

    /// An absolute path with its `.` and `..` worked out and no empty or trailing segments.
    static func clean(_ path: String) -> String {
        var parts: [Substring] = []
        for seg in path.split(separator: "/", omittingEmptySubsequences: true) {
            if seg == ".." { if !parts.isEmpty { parts.removeLast() } } else if seg != "." { parts.append(seg) }
        }
        return "/" + parts.joined(separator: "/")
    }
}
