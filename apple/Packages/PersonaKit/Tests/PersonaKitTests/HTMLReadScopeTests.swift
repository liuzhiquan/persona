import Foundation
import Testing
@testable import PersonaKit

/// The files beside an .html page its preview reads with scripts and network on, replayed from the cases the web shares
/// (spec/fixtures/html-preview-reads).
struct HTMLReadScopeTests {
    private static let fixtureURL = URL(fileURLWithPath: #filePath)
        .deletingLastPathComponent()
        .deletingLastPathComponent()
        .deletingLastPathComponent()
        .deletingLastPathComponent()
        .deletingLastPathComponent()
        .deletingLastPathComponent()
        .appendingPathComponent("spec/fixtures/html-preview-reads/reads.json")

    private struct FixtureFile: Decodable {
        struct Case: Decodable {
            struct Input: Decodable {
                let page: String
                let cwd: String?
                let home: String?
                let ref: String
                let dir: String?
            }
            struct Root: Decodable {
                let folder: String
                let subfolders: Bool
            }
            struct Expected: Decodable {
                let roots: [Root]
                let path: String
                let read: Bool
            }
            let name: String
            let input: Input
            let expected: Expected
        }
        let types: [String]
        let cases: [Case]
    }

    private static func fixture() throws -> FixtureFile {
        try JSONDecoder().decode(FixtureFile.self, from: Data(contentsOf: fixtureURL))
    }

    @Test func typesAreTheSharedList() throws {
        #expect(Set(try Self.fixture().types) == HTMLPageSite.types)
    }

    @Test func sharedCases() throws {
        let cases = try Self.fixture().cases
        #expect(!cases.isEmpty)
        for c in cases {
            let scope = HTMLReadScope(page: c.input.page, cwd: c.input.cwd, home: c.input.home)
            let dir = c.input.dir ?? ((HTMLReadScope.expand(c.input.page, c.input.home) ?? c.input.page) as NSString).deletingLastPathComponent
            let path = HTMLResources.resolve(dir, c.input.ref)
            #expect(scope.roots.map(\.folder) == c.expected.roots.map(\.folder), "\(c.name): roots")
            #expect(scope.roots.map(\.subfolders) == c.expected.roots.map(\.subfolders), "\(c.name): subfolders")
            #expect(path == c.expected.path, "\(c.name): path")
            #expect(scope.reads(path) == c.expected.read, "\(c.name): read")
        }
    }

    /// Only what the scope allows is asked of the computer; the rest stays as written and counts as missing.
    @Test func inlineReadsOnlyWhatTheScopeAllows() async {
        let files: [String: Data] = [
            "/home/user/project/css/site.css": Data("h1 { background: url(../img/bg.png) }".utf8),
            "/home/user/project/img/bg.png": Data([1, 2, 3]),
            "/home/user/notes/private.css": Data("p {}".utf8),
            "/home/user/project/site/.cache/x.png": Data([4]),
        ]
        let asked = Asked()
        let html = """
            <link rel="stylesheet" href="../css/site.css"><link rel="stylesheet" href="../../notes/private.css">
            <img src=".cache/x.png"><img src="../../notes/private.css">
            """
        let scope = HTMLReadScope(page: "/home/user/project/site/index.html", cwd: "/home/user/project", home: "/home/user")
        let r = await HTMLResources.inline(html, dir: "/home/user/project/site", scope: scope) { path in
            await asked.add(path)
            return files[path]
        }
        #expect(await asked.paths == ["/home/user/project/css/site.css", "/home/user/project/img/bg.png"])
        #expect(r.html.contains("url(\"data:image/png;base64,AQID\")"))
        #expect(r.html.contains(#"href="../../notes/private.css""#) && r.html.contains(#"src=".cache/x.png""#))
        #expect(r.loaded == 2 && r.missing == 2)
        let open = await HTMLResources.inline(html, dir: "/home/user/project/site") { files[$0] }
        #expect(open.loaded == 4, "without a scope the page reads as before")
    }

    private actor Asked {
        var paths: [String] = []
        func add(_ path: String) { paths.append(path) }
    }
}
