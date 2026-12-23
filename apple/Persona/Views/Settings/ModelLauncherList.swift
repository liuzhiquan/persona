import Foundation

/// The provider list's sections after search. Keeping this pure makes the hidden/restore transitions testable without a hub.
nonisolated struct ModelLauncherGroups {
    var managed: [LauncherView]
    var builtin: [LauncherView]
    var zshrc: [LauncherView]
    var onPath: [LauncherView]
    var hidden: [LauncherView]

    init(_ launchers: [LauncherView]) {
        managed = launchers.filter(\.managed)
        builtin = launchers.filter { $0.builtin && $0.hidden != true }
        zshrc = launchers.filter { $0.source == "zshrc" && $0.hidden != true }
        // A wrapper script on PATH or a runtime's launcher (agy, omp): a computer's, but not from an rc file.
        onPath = launchers.filter { !$0.managed && !$0.builtin && $0.source != "zshrc" && $0.hidden != true }
        // Built-ins join the other computer launchers here so they can be opened and restored.
        hidden = launchers.filter { !$0.managed && $0.hidden == true }
    }
}

nonisolated enum ModelLauncherList {
    /// Name, model, gateway host, or a machine's name.
    static func matching(_ launchers: [LauncherView], query: String, machineName: (String) -> String) -> [LauncherView] {
        let q = query.trimmingCharacters(in: .whitespaces)
        guard !q.isEmpty else { return launchers }
        return launchers.filter { l in
            let machines = (l.machines ?? []).map { machineName($0) }
            return ([l.name, l.model ?? "", l.smallModel ?? "", l.baseURL ?? ""] + machines)
                .contains { $0.localizedCaseInsensitiveContains(q) }
        }
    }

    static func builtinTitle(_ launcher: LauncherView, machine: String) -> String {
        String(localized: "Built-in \(launcher.name) · \(machine)")
    }

    static func builtinVersion(_ launcher: LauncherView, machine: String) -> String {
        let productName = launcher.name.caseInsensitiveCompare("claude") == .orderedSame ? "Claude Code" : launcher.title
        return launcher.versions?[machine].map { "\(productName) \($0)" } ?? productName
    }
}
