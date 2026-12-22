import XCTest
@testable import Persona

/// Settings › Model Providers: grouping and built-in rows follow the same hidden/restore contract as the web list.
final class ModelLauncherListTests: XCTestCase {
    private func launcher(
        _ name: String,
        source: String,
        hidden: Bool? = nil,
        machines: [String]? = nil,
        versions: [String: String]? = nil,
        agent: String? = nil
    ) -> LauncherView {
        LauncherView(name: name, source: source, machines: machines, hidden: hidden, versions: versions, agent: agent)
    }

    func testHiddenBuiltinLeavesBuiltinAndJoinsHidden() {
        let groups = ModelLauncherGroups([
            launcher("claude", source: "builtin", machines: ["m1"]),
            launcher("codex", source: "builtin", hidden: true, machines: ["m2"]),
        ])

        XCTAssertEqual(groups.builtin.map(\.name), ["claude"])
        XCTAssertEqual(groups.hidden.map(\.name), ["codex"])
    }

    func testHiddenPathZshrcAndRuntimeLaunchersJoinHidden() {
        let groups = ModelLauncherGroups([
            launcher("path-visible", source: "path"),
            launcher("path-hidden", source: "path", hidden: true),
            launcher("zshrc-visible", source: "zshrc"),
            launcher("zshrc-hidden", source: "zshrc", hidden: true),
            launcher("agy-hidden", source: "agy", hidden: true),
        ])

        XCTAssertEqual(groups.onPath.map(\.name), ["path-visible"])
        XCTAssertEqual(groups.zshrc.map(\.name), ["zshrc-visible"])
        XCTAssertEqual(groups.hidden.map(\.name), ["path-hidden", "zshrc-hidden", "agy-hidden"])
    }

    func testManagedLauncherStaysManagedEvenWhenMarkedHidden() {
        let groups = ModelLauncherGroups([launcher("stored", source: "persona", hidden: true)])

        XCTAssertEqual(groups.managed.map(\.name), ["stored"])
        XCTAssertTrue(groups.hidden.isEmpty)
        XCTAssertTrue(groups.onPath.isEmpty)
    }

    func testSearchFindsHiddenBuiltinByNameAndMachine() {
        let all = [
            launcher("codex", source: "builtin", hidden: true, machines: ["m1"]),
            launcher("other", source: "zshrc", machines: ["m2"]),
        ]
        for query in ["codex", "studio"] {
            let filtered = ModelLauncherList.matching(all, query: query) { $0 == "m1" ? "Studio" : $0 }
            XCTAssertEqual(filtered.map(\.name), ["codex"])
            XCTAssertEqual(ModelLauncherGroups(filtered).hidden.map(\.name), ["codex"])
        }
        XCTAssertTrue(ModelLauncherList.matching(all, query: "missing") { $0 }.isEmpty)
    }

    func testRestoreMovesBuiltinFromHiddenBackToBuiltin() {
        var restored = launcher("claude", source: "builtin", hidden: true, machines: ["m1"])
        var groups = ModelLauncherGroups([restored])
        XCTAssertTrue(groups.builtin.isEmpty)
        XCTAssertEqual(groups.hidden.map(\.name), ["claude"])

        restored.hidden = false
        groups = ModelLauncherGroups([restored])
        XCTAssertEqual(groups.builtin.map(\.name), ["claude"])
        XCTAssertTrue(groups.hidden.isEmpty)
    }

    func testBuiltinTitleUsesActualLauncherNameAndMachine() {
        let codex = launcher("codex-nightly", source: "builtin", machines: ["m1"], agent: "codex")
        let title = ModelLauncherList.builtinTitle(codex, machine: "Studio")

        XCTAssertTrue(title.contains("codex-nightly"), title)
        XCTAssertTrue(title.contains("Studio"), title)
        XCTAssertFalse(title.contains("claude"), title)
    }

    func testBuiltinVersionUsesTheRowsOwnMachine() {
        let claude = launcher("claude", source: "builtin", versions: ["m1": "2.1.0", "m2": "2.2.0"])

        XCTAssertEqual(ModelLauncherList.builtinVersion(claude, machine: "m1"), "Claude Code 2.1.0")
        XCTAssertEqual(ModelLauncherList.builtinVersion(claude, machine: "m2"), "Claude Code 2.2.0")
        XCTAssertEqual(ModelLauncherList.builtinVersion(claude, machine: "m3"), "Claude Code")
        XCTAssertEqual(ModelLauncherList.builtinVersion(launcher("CLAUDE", source: "builtin"), machine: "m1"), "Claude Code")
    }

    func testNonClaudeBuiltinVersionUsesItsOwnTitle() {
        let codex = launcher("codex-nightly", source: "builtin", versions: ["m1": "0.42.0"], agent: "codex")
        let withVersion = ModelLauncherList.builtinVersion(codex, machine: "m1")
        let withoutVersion = ModelLauncherList.builtinVersion(codex, machine: "m2")

        XCTAssertEqual(withVersion, "codex-nightly 0.42.0")
        XCTAssertEqual(withoutVersion, "codex-nightly")
        XCTAssertFalse(withVersion.contains("Claude Code"), withVersion)
        XCTAssertFalse(withoutVersion.contains("Claude Code"), withoutVersion)
    }
}
