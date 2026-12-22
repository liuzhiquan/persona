import Foundation

/// Lifecycle state of a UI v14 `stream protocol 2` assistant surface.
public nonisolated enum ExtensionSurfaceState: String, Equatable, Hashable, Sendable {
    case idle
    case streaming
    case committed
    case aborted
}

/// Validation / sequencing errors returned when applying a `stream protocol 2` frame.
public nonisolated enum ExtensionSurfaceStreamError: Error, Equatable, Sendable, CustomStringConvertible {
    case invalidProtocol(Int)
    case missingSurfaceID
    case surfaceIDMismatch(expected: String, got: String)
    case nonMonotonicSeq(last: Int64, got: Int64)
    case invalidState(op: String, state: ExtensionSurfaceState)
    case unsupportedUIVersion(Int)
    case missingFallback
    case invalidDisplayMode(String)
    case missingKey(String)
    case missingItem
    case itemKeyMismatch(expected: String, got: String)
    case unknownOp(String)
    case v14ValidationFailed([ExtensionV14Error])
    case registrationFailed(String)

    public var description: String {
        switch self {
        case .invalidProtocol(let p): "surface stream: protocol must be 2, got \(p)"
        case .missingSurfaceID: "surface stream: surface_id is required"
        case .surfaceIDMismatch(let e, let g): "surface stream: surface_id '\(g)' does not match '\(e)'"
        case .nonMonotonicSeq(let l, let g): "surface stream: seq \(g) must be greater than \(l)"
        case .invalidState(let op, let st): "surface stream: \(op) not allowed in state '\(st.rawValue)'"
        case .unsupportedUIVersion(let v): "surface stream: ui_version must be 14 or 15, got \(v)"
        case .missingFallback: "surface stream: fallback is required"
        case .invalidDisplayMode(let m): "surface stream: unknown display_mode '\(m)'"
        case .missingKey(let k): "surface stream: \(k) is required"
        case .missingItem: "surface stream: patch_item requires item unless remove is true"
        case .itemKeyMismatch(let e, let g): "surface stream: item.key '\(g)' does not match item_key '\(e)'"
        case .unknownOp(let op): "surface stream: unknown op '\(op)'"
        case .v14ValidationFailed(let errs): "surface stream: v14 validation failed: \(errs.map(\.description).joined(separator: "; "))"
        case .registrationFailed(let msg): "surface stream: \(msg)"
        }
    }
}

/// Client-side `stream protocol 2` (`assistant_surface_stream`) incremental Surface Patch reducer.
/// Mirrors `sdk/go/wire/surfacestream.go` 1-for-1:
/// - Enforces protocol == 2, ui_version 14 or 15, surface_id match, and strictly monotonic seq.
/// - Applies `surface_begin`, `patch_model` (RFC 7396 Merge Patch), `patch_section`, `patch_item` (atomic),
///   `surface_commit`, and `surface_abort`.
/// - Keeps persistent `reply` and `open` actions strictly read-only locked until `surface_commit` succeeds
///   with `registered == true`. Local `Action.set` stays usable during streaming and after commit.
public nonisolated struct ExtensionSurfaceStreamReducer: Equatable, Sendable {
    public static let protocolVersion = 2
    public static let uiVersion = 15
    public static let validDisplayModes: Set<String> = ["inline", "side_panel", "fullscreen"]

    public struct SectionSlot: Equatable, Sendable {
        public var key: String
        public var title: String?
        public var footer: String?
        public var items: [(key: String, component: ExtensionComponent)]

        public static func == (lhs: SectionSlot, rhs: SectionSlot) -> Bool {
            lhs.key == rhs.key && lhs.title == rhs.title && lhs.footer == rhs.footer
                && lhs.items.count == rhs.items.count
                && zip(lhs.items, rhs.items).allSatisfy { $0.key == $1.key && $0.component == $1.component }
        }
    }

    private struct ItemSlotKey: Equatable, Hashable, Sendable {
        let sectionKey: String
        let itemKey: String
    }

    public private(set) var surfaceID: String
    public private(set) var state: ExtensionSurfaceState = .idle
    public private(set) var lastSeq: Int64 = 0
    public private(set) var registered = false
    public private(set) var viewKey: String = ""
    public private(set) var version: Int64 = 0
    public private(set) var abortReason: String?

    public private(set) var title: String?
    public private(set) var fallback: String = ""
    public private(set) var displayMode: String?
    public private(set) var model: [String: JSONValue] = [:]
    public private(set) var sections: [SectionSlot] = []
    public private(set) var bindings = ExtensionV14BindingMap()
    private var itemBindingMaps: [ItemSlotKey: ExtensionV14BindingMap] = [:]
    public private(set) var committedView: ExtensionView?

    public init(surfaceID: String = "") {
        self.surfaceID = surfaceID
    }

    /// True while idle, streaming, aborted, or committed-but-unregistered.
    public var isReadOnly: Bool {
        state != .committed || !registered
    }

    /// Reports whether `action` may execute right now on this surface.
    /// Local `Action.set` is allowed during streaming and after commit; persistent `reply`/`open` require `!isReadOnly`.
    public func canExecuteAction(_ action: ExtensionAction) -> Bool {
        guard state != .aborted, state != .idle else { return false }
        if let setTarget = action.set, !setTarget.additionalProperties.isEmpty {
            return true
        }
        if action.reply != nil || action.open != nil {
            return !isReadOnly
        }
        return state == .committed
    }

    /// Materializes the current progressive or committed surface into an `ExtensionView` snapshot for rendering.
    public func buildView() -> ExtensionView {
        let builtSections = sections.map { slot in
            ExtensionSection(
                key: slot.key,
                title: slot.title,
                footer: slot.footer,
                items: slot.items.map(\.component)
            )
        }
        let view = ExtensionView(
            title: title,
            sections: builtSections,
            fallback: fallback.isEmpty ? nil : fallback,
            model: model.isEmpty ? nil : ExtensionDataModel(additionalProperties: model),
            displayMode: displayMode
        )
        if bindings.isEmpty {
            ExtensionV14BindingCache.shared.remove(for: view)
        } else {
            ExtensionV14BindingCache.shared.store(bindings, for: view)
        }
        return view
    }

    /// Decodes a raw JSONL `SurfaceStreamFrame` line and applies it (preserving any `$expr` bindings on `patch_item`).
    public mutating func applyJSON(_ raw: Data) throws(ExtensionSurfaceStreamError) {
        guard let frame = try? JSON.decoder.decode(ExtensionSurfaceStreamFrame.self, from: raw) else {
            throw .unknownOp("invalid_json")
        }
        var itemBindings: ExtensionV14BindingMap?
        if case .patchItem(let p) = frame,
           let root = try? JSON.decoder.decode(JSONValue.self, from: raw),
           case .object(let dict) = root,
           let rawItem = dict["item"] {
            itemBindings = ExtensionV14Bindings.extractComponentBindings(from: rawItem, itemKey: p.itemKey)
        }
        try apply(frame, itemBindings: itemBindings)
    }

    /// Applies a Hub-relayed `ExtensionSurfaceStreamEnvelope`, respecting its authoritative `readonly` flag.
    public mutating func applyEnvelope(
        _ envelope: ExtensionSurfaceStreamEnvelope,
        rawFrameData: Data? = nil
    ) throws(ExtensionSurfaceStreamError) {
        guard let frame = envelope.frame else {
            throw .unknownOp("missing_frame")
        }
        var itemBindings: ExtensionV14BindingMap?
        if let rawFrameData, case .patchItem(let p) = frame,
           let root = try? JSON.decoder.decode(JSONValue.self, from: rawFrameData),
           case .object(let dict) = root,
           let rawItem = dict["item"] {
            itemBindings = ExtensionV14Bindings.extractComponentBindings(from: rawItem, itemKey: p.itemKey)
        }
        try apply(frame, itemBindings: itemBindings)
        if envelope.readonly {
            registered = false
        }
    }

    /// Validates sequencing, identity, and semantics of one `stream protocol 2` frame and updates state.
    public mutating func apply(
        _ frame: ExtensionSurfaceStreamFrame,
        itemBindings: ExtensionV14BindingMap? = nil
    ) throws(ExtensionSurfaceStreamError) {
        // Dispatch by tag into @inline(never) per-frame helpers so -Onone never reserves stack slots for all
        // ExtensionSurfaceStreamFrame variants in one frame (#38731).
        if case .unknown(let op) = frame {
            throw .unknownOp(op)
        }
        switch frame.op {
        case "surface_begin": try applySurfaceBegin(frame)
        case "patch_model": try applyPatchModel(frame)
        case "patch_section": try applyPatchSection(frame)
        case "patch_item": try applyPatchItem(frame, itemBindings: itemBindings)
        case "surface_commit": try applySurfaceCommit(frame)
        case "surface_abort": try applySurfaceAbort(frame)
        default: throw .unknownOp(frame.op)
        }
    }

    @inline(never)
    private mutating func applySurfaceBegin(_ frame: ExtensionSurfaceStreamFrame) throws(ExtensionSurfaceStreamError) {
        guard case .surfaceBegin(let f) = frame else { return }
        try checkHeader(protocol: f.protocol, surfaceID: f.surfaceId, seq: f.seq)
        guard state == .idle else { throw .invalidState(op: "surface_begin", state: state) }
        guard (14...Self.uiVersion).contains(f.uiVersion) else { throw .unsupportedUIVersion(f.uiVersion) }
        let trimmedFallback = f.fallback.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmedFallback.isEmpty else { throw .missingFallback }
        if let dm = f.displayMode, !dm.isEmpty, !Self.validDisplayModes.contains(dm) {
            throw .invalidDisplayMode(dm)
        }
        if let initModel = f.model {
            do { try ExtensionV14Expr.validateDataModel(initModel) }
            catch { throw .v14ValidationFailed([error]) }
        }
        title = f.title
        fallback = f.fallback
        displayMode = f.displayMode
        model = f.model?.additionalProperties ?? [:]
        sections = []
        itemBindingMaps = [:]
        bindings = ExtensionV14BindingMap()
        committedView = nil
        registered = false
        state = .streaming
        lastSeq = f.seq
    }

    @inline(never)
    private mutating func applyPatchModel(_ frame: ExtensionSurfaceStreamFrame) throws(ExtensionSurfaceStreamError) {
        guard case .patchModel(let f) = frame else { return }
        try checkHeader(protocol: f.protocol, surfaceID: f.surfaceId, seq: f.seq)
        guard state == .streaming else { throw .invalidState(op: "patch_model", state: state) }
        do { try ExtensionV14Expr.validateDataModel(f.patch) }
        catch { throw .v14ValidationFailed([error]) }
        let merged = Self.applyMergePatch(base: model, patch: f.patch.additionalProperties)
        do { try ExtensionV14Expr.validateDataModel(merged) }
        catch { throw .v14ValidationFailed([error]) }
        model = merged
        lastSeq = f.seq
    }

    @inline(never)
    private mutating func applyPatchSection(_ frame: ExtensionSurfaceStreamFrame) throws(ExtensionSurfaceStreamError) {
        guard case .patchSection(let f) = frame else { return }
        try checkHeader(protocol: f.protocol, surfaceID: f.surfaceId, seq: f.seq)
        guard state == .streaming else { throw .invalidState(op: "patch_section", state: state) }
        guard !f.sectionKey.isEmpty else { throw .missingKey("section_key") }
        let idx = sections.firstIndex { $0.key == f.sectionKey }
        if f.remove == true {
            if let idx {
                for entry in sections[idx].items {
                    itemBindingMaps.removeValue(forKey: ItemSlotKey(sectionKey: f.sectionKey, itemKey: entry.key))
                }
                sections.remove(at: idx)
                rebuildBindings()
            }
            lastSeq = f.seq
            return
        }
        if let idx {
            var slot = sections[idx]
            if let title = f.title, !title.isEmpty {
                slot.title = title
            }
            if let footer = f.footer, !footer.isEmpty {
                slot.footer = footer
            }
            if let before = f.beforeSection, !before.isEmpty, before != f.sectionKey,
               sections.contains(where: { $0.key == before }) {
                sections.remove(at: idx)
                if let pos = sections.firstIndex(where: { $0.key == before }) {
                    sections.insert(slot, at: pos)
                } else {
                    sections.append(slot)
                }
                rebuildBindings()
            } else {
                sections[idx] = slot
            }
        } else {
            let slot = SectionSlot(key: f.sectionKey, title: f.title, footer: f.footer, items: [])
            if let before = f.beforeSection, !before.isEmpty,
               let pos = sections.firstIndex(where: { $0.key == before }) {
                sections.insert(slot, at: pos)
            } else {
                sections.append(slot)
            }
        }
        lastSeq = f.seq
    }

    @inline(never)
    private mutating func applyPatchItem(
        _ frame: ExtensionSurfaceStreamFrame,
        itemBindings: ExtensionV14BindingMap?
    ) throws(ExtensionSurfaceStreamError) {
        guard case .patchItem(let f) = frame else { return }
        try checkHeader(protocol: f.protocol, surfaceID: f.surfaceId, seq: f.seq)
        guard state == .streaming else { throw .invalidState(op: "patch_item", state: state) }
        guard !f.sectionKey.isEmpty else { throw .missingKey("section_key") }
        guard !f.itemKey.isEmpty else { throw .missingKey("item_key") }

        let slotKey = ItemSlotKey(sectionKey: f.sectionKey, itemKey: f.itemKey)
        if f.remove == true {
            if let sIdx = sections.firstIndex(where: { $0.key == f.sectionKey }),
               let itemIdx = sections[sIdx].items.firstIndex(where: { $0.key == f.itemKey }) {
                sections[sIdx].items.remove(at: itemIdx)
            }
            itemBindingMaps.removeValue(forKey: slotKey)
            rebuildBindings()
            lastSeq = f.seq
            return
        }
        guard let rawItem = f.item else { throw .missingItem }
        let item = try Self.normalizeComponentKey(rawItem, expectedKey: f.itemKey)
        upsertItem(sectionKey: f.sectionKey, itemKey: f.itemKey, beforeItem: f.beforeItem, component: item)
        // Store per-slot bindings and rebuild from surviving items so replaced/removed items never
        // leave stale `$expr` entries in keyedBindings, keyedSubItemBindings, or actionValues.
        if var itemBindings, !itemBindings.isEmpty {
            // Stream protocol 2 items are addressed by stable `itemKey`; drop synthetic `(0, 0)`
            // positional paths so replaced or reordered items never leak stale positional bindings.
            itemBindings.itemBindings.removeAll()
            itemBindings.subItemBindings.removeAll()
            if !itemBindings.isEmpty {
                itemBindingMaps[slotKey] = itemBindings
            } else {
                itemBindingMaps.removeValue(forKey: slotKey)
            }
        } else {
            itemBindingMaps.removeValue(forKey: slotKey)
        }
        rebuildBindings()
        lastSeq = f.seq
    }

    @inline(never)
    private mutating func upsertItem(
        sectionKey: String,
        itemKey: String,
        beforeItem: String?,
        component: ExtensionComponent
    ) {
        var secIdx = sections.firstIndex { $0.key == sectionKey }
        if secIdx == nil {
            sections.append(SectionSlot(key: sectionKey, title: nil, footer: nil, items: []))
            secIdx = sections.count - 1
        }
        guard let sIdx = secIdx else { return }
        let itemIdx = sections[sIdx].items.firstIndex { $0.key == itemKey }
        let entry = (key: itemKey, component: component)
        if let itemIdx {
            if let before = beforeItem, !before.isEmpty, before != itemKey,
               sections[sIdx].items.contains(where: { $0.key == before }) {
                sections[sIdx].items.remove(at: itemIdx)
                if let pos = sections[sIdx].items.firstIndex(where: { $0.key == before }) {
                    sections[sIdx].items.insert(entry, at: pos)
                } else {
                    sections[sIdx].items.append(entry)
                }
            } else {
                sections[sIdx].items[itemIdx] = entry
            }
        } else if let before = beforeItem, !before.isEmpty,
                  let pos = sections[sIdx].items.firstIndex(where: { $0.key == before }) {
            sections[sIdx].items.insert(entry, at: pos)
        } else {
            sections[sIdx].items.append(entry)
        }
    }

    @inline(never)
    private mutating func applySurfaceCommit(_ frame: ExtensionSurfaceStreamFrame) throws(ExtensionSurfaceStreamError) {
        guard case .surfaceCommit(let f) = frame else { return }
        try checkHeader(protocol: f.protocol, surfaceID: f.surfaceId, seq: f.seq)
        guard state == .streaming else { throw .invalidState(op: "surface_commit", state: state) }
        let candidate = buildView()
        let errors = ExtensionV14Bindings.validate(view: candidate, bindings: bindings)
        if !errors.isEmpty {
            abortInternal(seq: f.seq, reason: errors.map(\.description).joined(separator: "; "))
            throw .v14ValidationFailed(errors)
        }
        committedView = candidate
        state = .committed
        lastSeq = f.seq
        if f.registered == true {
            registered = true
            viewKey = f.viewKey ?? ""
            version = f.version ?? 1
        }
    }

    @inline(never)
    private mutating func applySurfaceAbort(_ frame: ExtensionSurfaceStreamFrame) throws(ExtensionSurfaceStreamError) {
        guard case .surfaceAbort(let f) = frame else { return }
        try checkHeader(protocol: f.protocol, surfaceID: f.surfaceId, seq: f.seq)
        guard state != .committed, state != .aborted else {
            throw .invalidState(op: "surface_abort", state: state)
        }
        if let override = f.fallback, !override.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            fallback = override
        }
        abortInternal(seq: f.seq, reason: f.reason)
    }

    /// Marks the committed surface as durably registered by the Hub, lifting the read-only lock.
    public mutating func markRegistered(viewKey: String, version: Int64) throws(ExtensionSurfaceStreamError) {
        guard state == .committed, committedView != nil else {
            throw .registrationFailed("cannot mark registered before surface_commit passes")
        }
        guard !viewKey.isEmpty, version >= 1 else {
            throw .registrationFailed("viewKey and positive version are required")
        }
        self.registered = true
        self.viewKey = viewKey
        self.version = version
    }

    // MARK: - Private helpers

    private mutating func rebuildBindings() {
        var rebuilt = ExtensionV14BindingMap()
        for section in sections {
            for entry in section.items {
                let slotKey = ItemSlotKey(sectionKey: section.key, itemKey: entry.key)
                if let itemMap = itemBindingMaps[slotKey], !itemMap.isEmpty {
                    rebuilt.merge(itemMap)
                }
            }
        }
        bindings = rebuilt
    }

    private mutating func checkHeader(protocol proto: Int, surfaceID sid: ExtensionSurfaceID, seq: Int64) throws(ExtensionSurfaceStreamError) {
        let rawID = sid.rawValue
        guard proto == Self.protocolVersion else { throw .invalidProtocol(proto) }
        guard !rawID.isEmpty else { throw .missingSurfaceID }
        if surfaceID.isEmpty {
            surfaceID = rawID
        } else if rawID != surfaceID {
            throw .surfaceIDMismatch(expected: surfaceID, got: rawID)
        }
        guard seq > 0, seq > lastSeq else {
            throw .nonMonotonicSeq(last: lastSeq, got: seq)
        }
    }

    private mutating func abortInternal(seq: Int64, reason: String?) {
        state = .aborted
        registered = false
        committedView = nil
        abortReason = reason
        if seq > lastSeq { lastSeq = seq }
    }

    /// Validates that any embedded component `key` matches `expectedKey` and normalizes missing/empty keys
    /// to `expectedKey` (mirroring Go `sdk/go/wire/surfacestream.go`), keeping keyed `$expr` bindings consistent.
    /// Dispatches through one function value into per-variant closures so `-Onone` never reserves stack slots for
    /// all 34 `ExtensionComponent` payloads in one frame (#38731).
    private static func normalizeComponentKey(
        _ component: ExtensionComponent,
        expectedKey: String
    ) throws(ExtensionSurfaceStreamError) -> ExtensionComponent {
        if case .unknown(let type) = component {
            throw .unknownOp(type)
        }
        let normalize: (ExtensionComponent, String) -> Result<ExtensionComponent, ExtensionSurfaceStreamError>
        switch component.type {
        case "text": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.text) { if case .text(let c) = $0 { c } else { nil } } }
        case "metric": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.metric) { if case .metric(let c) = $0 { c } else { nil } } }
        case "progress": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.progress) { if case .progress(let c) = $0 { c } else { nil } } }
        case "row": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.row) { if case .row(let c) = $0 { c } else { nil } } }
        case "button": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.button) { if case .button(let c) = $0 { c } else { nil } } }
        case "link": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.link) { if case .link(let c) = $0 { c } else { nil } } }
        case "field": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.field) { if case .field(let c) = $0 { c } else { nil } } }
        case "divider": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.divider) { if case .divider(let c) = $0 { c } else { nil } } }
        case "chart": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.chart) { if case .chart(let c) = $0 { c } else { nil } } }
        case "stat_grid": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.statGrid) { if case .statGrid(let c) = $0 { c } else { nil } } }
        case "segmented": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.segmented) { if case .segmented(let c) = $0 { c } else { nil } } }
        case "markdown": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.markdown) { if case .markdown(let c) = $0 { c } else { nil } } }
        case "table": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.table) { if case .table(let c) = $0 { c } else { nil } } }
        case "empty": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.empty) { if case .empty(let c) = $0 { c } else { nil } } }
        case "loading": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.loading) { if case .loading(let c) = $0 { c } else { nil } } }
        case "html": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.html) { if case .html(let c) = $0 { c } else { nil } } }
        case "header": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.header) { if case .header(let c) = $0 { c } else { nil } } }
        case "breadcrumb": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.breadcrumb) { if case .breadcrumb(let c) = $0 { c } else { nil } } }
        case "file_tree": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.fileTree) { if case .fileTree(let c) = $0 { c } else { nil } } }
        case "code": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.code) { if case .code(let c) = $0 { c } else { nil } } }
        case "diff": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.diff) { if case .diff(let c) = $0 { c } else { nil } } }
        case "comment_thread": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.commentThread) { if case .commentThread(let c) = $0 { c } else { nil } } }
        case "composer": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.composer) { if case .composer(let c) = $0 { c } else { nil } } }
        case "image": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.image) { if case .image(let c) = $0 { c } else { nil } } }
        case "grid": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.grid) { if case .grid(let c) = $0 { c } else { nil } } }
        case "carousel": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.carousel) { if case .carousel(let c) = $0 { c } else { nil } } }
        case "graph": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.graph) { if case .graph(let c) = $0 { c } else { nil } } }
        case "scene": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.scene) { if case .scene(let c) = $0 { c } else { nil } } }
        case "map": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.map) { if case .map(let c) = $0 { c } else { nil } } }
        case "cell_strip": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.cellStrip) { if case .cellStrip(let c) = $0 { c } else { nil } } }
        case "matrix_grid": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.matrixGrid) { if case .matrixGrid(let c) = $0 { c } else { nil } } }
        case "diagram": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.diagram) { if case .diagram(let c) = $0 { c } else { nil } } }
        case "formula": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.formula) { if case .formula(let c) = $0 { c } else { nil } } }
        case "control_bar": normalize = { Self.withCheckedKey($0, expectedKey: $1, \.key, wrap: ExtensionComponent.controlBar) { if case .controlBar(let c) = $0 { c } else { nil } } }
        default:
            throw .unknownOp(component.type)
        }
        return try normalize(component, expectedKey).get()
    }

    @inline(never)
    private static func withCheckedKey<T>(
        _ component: ExtensionComponent,
        expectedKey: String,
        _ keyPath: WritableKeyPath<T, String?>,
        wrap: (T) -> ExtensionComponent,
        extract: (ExtensionComponent) -> T?
    ) -> Result<ExtensionComponent, ExtensionSurfaceStreamError> {
        guard var payload = extract(component) else {
            return .failure(.unknownOp(component.type))
        }
        if let existing = payload[keyPath: keyPath], !existing.isEmpty, existing != expectedKey {
            return .failure(.itemKeyMismatch(expected: expectedKey, got: existing))
        }
        payload[keyPath: keyPath] = expectedKey
        return .success(wrap(payload))
    }

    /// RFC 7396 Merge Patch subset: `.null` removes keys, nested objects merge recursively, arrays/scalars replace.
    public static func applyMergePatch(base: [String: JSONValue], patch: [String: JSONValue]) -> [String: JSONValue] {
        var out = base
        for (k, pv) in patch {
            switch pv {
            case .null:
                out.removeValue(forKey: k)
            case .object(let pMap):
                if case .object(let bMap)? = out[k] {
                    out[k] = .object(applyMergePatch(base: bMap, patch: pMap))
                } else {
                    out[k] = .object(applyMergePatch(base: [:], patch: pMap))
                }
            default:
                out[k] = pv
            }
        }
        return out
    }
}
