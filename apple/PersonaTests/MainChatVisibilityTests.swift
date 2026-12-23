import Foundation
import Testing
@testable import Persona
import PersonaWire

/// Formal replies stay on the main timeline after streaming, an unanswered owner turn is not split by automated inputs,
/// and the flipped list is not rebuilt without end (#38608).
@MainActor struct MainChatVisibilityTests {
    private func item(_ seq: Int, role: String = "assistant", kind: ItemKind = .text, text: String = "Synthetic answer") -> Item {
        Item(id: "synthetic-\(seq)#0", seq: seq, role: role, kind: kind, text: text)
    }

    private func owner(_ seq: Int, queued: Bool = false) -> Item {
        var value = item(seq, role: "user", text: "Synthetic owner request \(seq)")
        value.queued = queued ? true : nil
        return value
    }

    private func notice(_ seq: Int) -> Item {
        var value = item(seq, role: "user", text: "Synthetic system notice")
        value.injected = Injected(kind: "system", state: "supervise", line: "Synthetic supervision", level: "triage")
        return value
    }

    private func relay(_ seq: Int) -> Item {
        var value = item(seq, role: "user", text: "Synthetic relay")
        value.source = .object(["kind": .string("conversation"), "conversation_id": .string("leader"), "title": .string("Review")])
        return value
    }

    private func wake(_ seq: Int) -> Item {
        var value = item(seq, role: "system", kind: .notice, text: "Synthetic background command completed")
        value.wake = true
        return value
    }

    private func call(_ seq: Int, _ name: String = "Bash", id: String, result: String = "ok") -> [Item] {
        var use = item(seq, kind: .toolUse, text: "")
        use.toolName = name
        use.toolUseID = id
        var answer = item(seq + 1, role: "user", kind: .toolResult, text: result)
        answer.toolUseID = id
        return [use, answer]
    }

    private func finish(_ seq: Int, _ receipt: String) -> [Item] {
        call(seq, "mcp__persona__supervision_finish", id: "finish-\(seq)", result: receipt)
    }

    private func turns(_ items: [Item]) -> [Turn] {
        ChatStore.rebuild(items, settled: nil).blocks.compactMap { if case .turn(let t) = $0 { t } else { nil } }
    }

    private func build(_ items: [Item], detach: Bool = false) -> [ChatLine] {
        ChatLines(openWork: [], foldSupervision: true, foldBackground: true, main: true, detachBackground: detach)
            .build(ChatStore.rebuild(items, settled: nil).blocks, live: nil)
    }

    private func shownTexts(_ lines: [ChatLine]) -> [String] {
        lines.compactMap { if case .row(.assistant(let i)) = $0.content { i.text } else { nil } }
    }

    private func foldedRounds(_ lines: [ChatLine]) -> Int {
        lines.filter {
            switch $0.content {
            case .supervision, .backgroundGroup: true
            default: false
            }
        }.count
    }

    // MARK: Mid-turn inputs

    @Test(arguments: ["notice", "relay", "wake"])
    func anAutomatedInputDoesNotSplitAnUnansweredOwnerTurn(kind: String) {
        let input = kind == "notice" ? notice(5) : kind == "relay" ? relay(5) : wake(5)
        let items = [owner(1), item(2, text: "Checking the synthetic data")] + call(3, id: "a")
            + [input] + call(6, id: "b") + [item(8, text: "Here is the synthetic result")]

        let found = turns(items)
        #expect(found.count == 1)
        #expect(found.first?.continued == (kind == "wake" ? [] : [input.id]))
        let lines = build(items)
        #expect(shownTexts(lines).contains("Here is the synthetic result"))
        #expect(foldedRounds(lines) == 0)
    }

    @Test func anInterjectionAfterANoticeStaysInTheOwnerTurn() {
        let items = [owner(1)] + call(2, id: "a") + [notice(4), owner(5, queued: true)] + call(6, id: "b")
            + [item(8, text: "Both synthetic requests are done")]

        #expect(turns(items).count == 1)
        let lines = build(items)
        #expect(foldedRounds(lines) == 0)
        #expect(lines.contains { if case .row(.user(let i)) = $0.content { i.id == owner(5).id } else { false } })
        #expect(shownTexts(lines).contains("Both synthetic requests are done"))
    }

    @Test func anAutomatedInputAfterTheAnswerStartsItsOwnExchange() {
        let items = [owner(1)] + call(2, id: "a") + [item(4, text: "Synthetic final answer"), notice(5), item(6, text: "Noted")]

        #expect(turns(items).count == 2)
    }

    @Test func aRecordedTurnEndKeepsTheNextInputApart() {
        let items = [owner(1)] + call(2, id: "a") + [item(4, role: "system", kind: .turnDuration, text: ""), notice(5), item(6, text: "Noted")]

        #expect(turns(items).count == 2)
    }

    @Test func aStretchThatClosesQuietlyStandsAlone() {
        let silent = [owner(1)] + call(2, id: "a") + [notice(4)] + finish(5, #"{"visibility":"silent"}"#)
        #expect(turns(silent).count == 2)

        // Words written after the quiet close are the owner's answer again.
        #expect(turns(silent + [item(7, text: "Synthetic answer after all")]).count == 1)
    }

    @Test func theIncrementalRebuildNeverCutsAtAnAutomatedInput() {
        let items = [owner(1)] + call(2, id: "a") + [item(4, text: "First"), owner(5)] + call(6, id: "b")
            + [notice(8), item(9, text: "Synthetic result")]
        let rows = ChatStore.buildRows(items)

        let first = ChatStore.rebuild(Array(items.dropLast(2)), settled: nil)
        let next = ChatStore.rebuild(items, settled: first.settled)

        #expect(next.rows == rows)
        #expect(next.blocks == ChatBlock.build(rows))
        #expect(next.blocks.count == 2)
    }

    // MARK: Formal replies

    @Test(arguments: ["relay", "supervision"])
    func aBackgroundRoundsFormalReplyStaysAfterStreaming(kind: String) {
        let input = kind == "relay" ? relay(1) : notice(1)
        let items = [input] + call(2, id: "a") + [item(4, text: "Synthetic formal reply")]

        #expect(shownTexts(build(items)).contains("Synthetic formal reply"))
    }

    @Test(arguments: [(#"{"visibility":"silent"}"#, false), (#"{"visibility":"silent","noop":true}"#, true),
                      (#"{"visibility":"silent","downgraded":true}"#, true)])
    func onlyARecordedSilentFinishFoldsAReply(receipt: String, shown: Bool) {
        let items = [relay(1), item(2, text: "Synthetic formal reply")] + finish(3, receipt)

        #expect(shownTexts(build(items)).contains("Synthetic formal reply") == shown)
    }

    @Test func aConfirmedQuietScheduledRunStaysFolded() {
        let items = [relay(1), item(2, text: "Nothing new")]
            + call(3, "mcp__persona__schedule_run_quiet", id: "q", result: #"{"quiet":true}"#)

        #expect(shownTexts(build(items)).isEmpty)
        #expect(foldedRounds(build(items)) == 1)
    }

    @Test func progressTextAloneStaysFolded() {
        let items = [relay(1), item(2, text: "Looking into it")] + call(3, id: "a")

        #expect(shownTexts(build(items)).isEmpty)
    }

    @Test func backgroundMovedToNotificationsKeepsItsOwnFold() {
        let items = [relay(1), item(2, text: "Synthetic formal reply")]

        #expect(shownTexts(build(items)).contains("Synthetic formal reply"))
        #expect(shownTexts(build(items, detach: true)).isEmpty)
    }

    // MARK: A background placeholder against raw pushes

    private func placeholder(scope: String? = "background") -> Item {
        var value = item(40, kind: .fold, text: "")
        value.fold = Fold(items: 3, tools: 1, thoughts: 0, until: nil, throughSeq: 42, throughID: "synthetic-42#0", scope: scope)
        return value
    }

    private func store(holding fold: Item) -> ChatStore {
        let store = ChatStore(key: SessionKey(machineID: "fixture", sessionID: "visibility-\(UUID())"))
        _ = store.apply([item(38), fold], span: ItemSpan(history: "h1", from: nil, to: 42, committedToSeq: 40),
                        backlog: true, hasMore: false)
        return store
    }

    @Test func aRawCopyOfAPlaceholdersRoundsKeepsThePlaceholder() {
        let fold = placeholder()
        let store = store(holding: fold)
        defer { store.stopCaching() }

        #expect(store.apply([item(41), item(42)], span: ItemSpan(history: "h1", from: 40, to: 42, committedToSeq: 40)) == .none)
        #expect(store.items.map(\.id) == [item(38).id, fold.id])

        #expect(store.apply([item(43)], span: ItemSpan(history: "h1", from: 42, to: 43, committedToSeq: 40)) == .none)
        #expect(store.items.map(\.id) == [item(38).id, fold.id, item(43).id])
    }

    @Test func aPromotedReplyOrAWorkFoldStillReadsThePageAgain() {
        var promoted = item(42)
        promoted.supervisionUser = true
        let placeholderStore = store(holding: placeholder())
        defer { placeholderStore.stopCaching() }
        #expect(placeholderStore.apply([item(41), promoted],
                                       span: ItemSpan(history: "h1", from: 40, to: 42, committedToSeq: 40)) == .reload)

        let workStore = store(holding: placeholder(scope: nil))
        defer { workStore.stopCaching() }
        #expect(workStore.apply([item(41), item(42)],
                                span: ItemSpan(history: "h1", from: 40, to: 42, committedToSeq: 40)) == .reload)
    }

    // MARK: List rebuild budget

    private func state(_ rows: [String], width: Int = 390) -> ListMendBudget.State {
        .init(conversation: SessionKey(machineID: "fixture", sessionID: "list"), width: width, rows: rows)
    }

    @Test func oneStateOfTheListIsBuiltAtMostTwice() {
        var budget = ListMendBudget()
        #expect((0..<5).map { _ in budget.spend(state(["a", "b"])) } == [true, true, false, false, false])
        let allowedWithAnotherRow = budget.spend(state(["a", "b", "c"]))
        #expect(allowedWithAnotherRow)
        let allowedAtAnotherWidth = budget.spend(state(["a", "b"], width: 844))
        #expect(allowedAtAnotherWidth)
    }

    @Test func aListFlippingBetweenTwoStatesRunsOutToo() {
        var budget = ListMendBudget()
        let builds = (0..<20).filter { budget.spend(state($0.isMultiple(of: 2) ? ["a"] : ["a", "b"])) }
        #expect(builds.count == 2 * ListMendBudget.limit)
    }
}

/// Apart from the suite above: it reads a view's layout numbers.
@MainActor struct AnswerPartRowHeightTests {
    @Test(arguments: [0, 4, 10, 12, 16] as [CGFloat])
    func anEmptyPartRowStillHasHeight(gap: CGFloat) {
        for index in [0, 1] {
            let height = AssistantTextPart.minimumHeight(index: index, gap: gap) + AssistantTextPart.topPadding(index: index, gap: gap)
            #expect(height > 1)
        }
    }
}
