import Foundation

/// Which files beside an .html page its preview reads when the page's scripts and network are both on (docs/apple/ios.md
/// 「File viewer」, spec/fixtures/html-preview-reads): files below one of `roots` with no folder or file name below that
/// root starting with a dot, of a kind a web page loads (`HTMLPageSite.types`). The roots are the page's folder and the
/// conversation's folder; that one only when it is absolute (`~` read against the home folder), the computer's home
/// folder is known, and it is neither `/` nor the home folder nor above it. The computer checks the same read again with
/// links followed (`file/download`'s `within`, given `roots`).
public nonisolated struct HTMLReadScope: Sendable, Equatable {
    /// Absolute, clean folders, the page's folder first.
    public let roots: [String]

    /// `page`: the page's path on the computer; `cwd`: the conversation's folder; `home`: the computer's home folder.
    public init(page: String, cwd: String?, home: String?) {
        var roots = [Self.clean(((Self.expand(page, home) ?? page) as NSString).deletingLastPathComponent)]
        if let home, let folder = Self.expand(cwd, home), folder.hasPrefix("/") {
            let c = Self.clean(folder), h = Self.clean(home)
            if c != "/", c != h, !h.hasPrefix(c + "/"), !roots.contains(c) { roots.append(c) }
        }
        self.roots = roots
    }

    /// Whether the preview reads `path`, absolute and clean as `HTMLResources.resolve` gives it.
    public func reads(_ path: String) -> Bool {
        guard HTMLPageSite.types.contains((path as NSString).pathExtension.lowercased()) else { return false }
        return roots.contains { root in
            let prefix = root == "/" ? "/" : root + "/"
            guard path.hasPrefix(prefix) else { return false }
            let below = path.dropFirst(prefix.count).split(separator: "/", omittingEmptySubsequences: false)
            return !below.isEmpty && below.allSatisfy { !$0.isEmpty && !$0.hasPrefix(".") }
        }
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
