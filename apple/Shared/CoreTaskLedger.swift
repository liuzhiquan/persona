import Foundation
import PersonaWire

/// A strict-domain write the target domain does not support. Someday is part of Personal To-dos only; a Core Task
/// refuses it locally instead of sending a request the Personal To-dos module would reject.
nonisolated struct TodoDomainUnsupportedError: LocalizedError, Equatable, Sendable {
    let operation: String

    var code: String { "task_\(operation)_unsupported" }

    var errorDescription: String? {
        switch operation {
        case "someday":
            String(localized: "Someday is only available for personal to-dos. [Todo Domain]")
        default:
            String(localized: "This action is only available for personal to-dos. [Todo Domain]")
        }
    }
}

nonisolated extension TodoItem {
    /// Project editing is a Core Task field; the Personal To-dos module rejects it.
    var allowsProjectEdit: Bool { domain == .task }
    /// Someday is a Personal To-dos field; Core Tasks have no Someday write route.
    var allowsSomedayAction: Bool { domain == .personal }

    /// Fold a Core Task list summary (`GET /api/v1/tasks`) onto this row. The summary owns the scalar fields it carries;
    /// everything the narrow list contract omits (`agents`, `supervision`, `ask`, `delivery`, `origin`, `check`, the
    /// notes, views and other detail fields) stays from the row loaded before.
    func mergingCoreSummary(_ summary: TodoItem) -> TodoItem {
        var out = self
        out.title = summary.title
        out.createdAt = summary.createdAt ?? out.createdAt
        out.updatedAt = summary.updatedAt ?? out.updatedAt
        out.doneAt = summary.doneAt
        out.cancelledAt = summary.cancelledAt
        out.dueAt = summary.dueAt
        out.priority = summary.priority
        out.manager = summary.manager ?? out.manager
        out.project = summary.project
        out.quiet = summary.quiet
        out.wait = summary.wait
        out.rolePipeline = summary.rolePipeline
        out.effectiveDirectionID = summary.effectiveDirectionID
        out.corePhase = summary.corePhase ?? out.corePhase
        if let askPending = summary.askPending {
            out.askPending = askPending
            // The list's `ask_pending` is authoritative: an ask that is no longer open must not stay on the row.
            if !askPending { out.ask = nil }
        }
        out.itemType = .task
        out.coreWriteReceipt = false
        return out
    }

    /// Fold a committed Core Task write receipt (`TaskWritten`, narrow scalars only) onto this row, preserving the rich
    /// detail fields and the existing views. The write's title, notes, lifecycle clocks and v2 scalars are authoritative.
    func mergingCoreWrite(_ written: TodoItem) -> TodoItem {
        var out = self
        out.title = written.title
        out.notes = written.notes
        out.createdAt = written.createdAt ?? out.createdAt
        out.updatedAt = written.updatedAt ?? out.updatedAt
        out.doneAt = written.doneAt
        out.reopenedAt = written.reopenedAt ?? out.reopenedAt
        out.seenAt = written.seenAt ?? out.seenAt
        out.cancelledAt = written.cancelledAt
        out.dueAt = written.dueAt
        out.priority = written.priority
        out.manager = written.manager ?? out.manager
        out.project = written.project
        out.quiet = written.quiet
        out.itemType = .task
        out.coreWriteReceipt = false
        out.keepListClassification(from: self)
        return out
    }

    /// Fold a fetched Core Task detail row over this row. The detail is authoritative for the rich fields it carries
    /// (notes, agents, supervision, ask, delivery, origin, checks, waits); fields the Core detail contract does not
    /// send stay from the list row loaded before.
    func mergingCoreDetail(_ detail: TodoItem) -> TodoItem {
        var out = detail
        out.manager = detail.manager ?? manager
        out.keepListClassification(from: self)
        out.itemType = .task
        out.notes = detail.notes?.isEmpty == true ? nil : detail.notes
        out.dueDate = detail.dueDate ?? dueDate
        out.remindAt = detail.remindAt ?? remindAt
        out.remindedAt = detail.remindedAt ?? remindedAt
        out.scheduleOnly = detail.scheduleOnly ?? scheduleOnly
        out.restoredAt = detail.restoredAt ?? restoredAt
        out.somedayUntil = detail.somedayUntil ?? somedayUntil
        out.directionID = detail.directionID ?? directionID
        out.kind = detail.kind ?? kind
        out.goalReview = detail.goalReview ?? goalReview
        out.spaces = detail.spaces ?? spaces
        out.corePhase = detail.corePhase ?? corePhase
        out.askPending = detail.askPending ?? askPending
        out.wait = detail.wait?.mappingCoreKind
        out.coreWriteReceipt = false
        return out
    }
}

nonisolated extension TodoWait {
    /// Core Task detail carries `CoreTaskWait` (`dependency`, `user`, `external`, …) while the shared row decoder reads
    /// the To-dos wait vocabulary; map those three Core-only kinds onto their display equivalents.
    var mappingCoreKind: TodoWait {
        guard case .unknown(let raw) = kind else { return self }
        let mapped: TodoWaitKind
        switch raw {
        case "dependency": mapped = .todoHandoff
        case "user": mapped = .personReply
        case "external": mapped = .externalEvent
        default: return self
        }
        return TodoWait(kind: mapped, waitingOn: waitingOn, reason: reason, wakeCondition: wakeCondition,
                        wakeAt: wakeAt, until: until, since: since, url: url, handoffTodoId: handoffTodoId,
                        contact: contact, prBlockers: prBlockers, step: step, watch: watch)
    }
}

nonisolated extension CoreTaskWait {
    /// A Core Task wait mapped to the shared view wait vocabulary the To-dos UI renders.
    var todoWait: TodoWait {
        let mapped: TodoWaitKind
        switch kind {
        case .user: mapped = .personReply
        case .external: mapped = .externalEvent
        case .dependency: mapped = .todoHandoff
        case .date: mapped = .date
        case .agent: mapped = .agent
        case .usageLimit: mapped = .usageLimit
        case .parked: mapped = .parked
        case .unknown(let raw): mapped = TodoWaitKind(rawValue: raw)
        }
        let blocked = (blockedBy ?? []).map(\.title).filter { !$0.isEmpty }
        return TodoWait(kind: mapped, waitingOn: blocked.first, reason: reason?.rawValue,
                        wakeAt: wakeAt, until: until)
    }
}

/// Builds the To-dos `view` of a Core Task row from its Core Task summaries and the detail loaded for rich fields.
/// The Core list contract has no view object, so the view is derived here from `phase`, `ask_pending`, `wait`,
/// `done_at`, `cancelled_at` and the detail row's supervision/ask when one was fetched. Fields a derived view cannot
/// compute (line, rank, steps, next change) are carried from the previous view so a refresh never erases loaded state.
nonisolated enum CoreTaskViewBuilder {
    static func view(for item: TodoItem, previous: TodoSummary? = nil) -> TodoSummary {
        let placed = placement(for: item)
        let closed = placed.phase == .done
        let asks = closed ? nil : asks(for: item)
        var view = TodoSummary(
            phase: placed.phase,
            section: placed.section,
            reason: placed.reason,
            line: previous?.line,
            since: previous?.since,
            nextChangeAt: previous?.nextChangeAt,
            rank: previous?.rank ?? 0,
            seen: previous?.seen,
            inactive: previous?.inactive,
            canWait: placed.section == .canWait ? true : nil,
            asks: asks ?? ((!closed && item.askPending == true) ? previous?.asks : nil),
            steps: previous?.steps
        )
        if view.section == .needsYou, item.ask?.isForBriefing == true, previous?.canWait == true {
            view.canWait = true
        }
        return view
    }

    private static func placement(for item: TodoItem) -> (phase: TodoPhase, section: TodoListSection, reason: TodoReason) {
        let raw = item.corePhase
        let closed = raw == "done" || raw == "cancelled" || item.isCancelled || (raw == nil && item.doneAt != nil)
        if closed {
            if raw == "cancelled" || item.isCancelled {
                return (.done, .done, .canceled)
            }
            return (.done, .done, .completed)
        }
        if raw == "pending_review" || item.reviewState == .userCheck {
            return (.ready, .justFinished, .verify)
        }
        if raw == "working" || item.reviewState == .pendingReview {
            return (.working, .working, raw == "working" ? .agentRunning : .personaWorking)
        }
        if raw == "waiting" || item.wait != nil {
            return (.waiting, .waiting, .parked)
        }
        let hasAsk = decisionAsk(for: item) != nil
        let ownerNeeds = raw == "needs_you" || item.askPending == true || hasAsk || item.waitsForOwner
            || item.reviewState == .needsUser || item.delivery?.waitsForOwner == true
        if ownerNeeds {
            if let ask = item.ask, ask.isForBriefing, hasAsk {
                return (.needsYou, .canWait, .canWait)
            }
            let reason: TodoReason
            if item.failedToStart {
                reason = .failedStart
            } else if hasAsk || item.waitsForOwner || item.reviewState == .needsUser || item.delivery?.waitsForOwner == true {
                reason = .ownerDecides
            } else {
                reason = .agentAsks
            }
            return (.needsYou, .needsYou, reason)
        }
        if item.failedToStart {
            return (.todo, .todo, .failedStart)
        }
        return (.todo, .todo, .rest)
    }

    private static func decisionAsk(for item: TodoItem) -> TodoAsk? {
        guard !item.decisionDismissed, let ask = item.ask, !ask.askedAt.isEmpty else { return nil }
        let isDecision = ask.outcome == "decide" || ask.outcome == "cannot"
            || ((ask.outcome ?? "").isEmpty && !(ask.options?.isEmpty ?? true))
        return isDecision ? ask : nil
    }

    private static func asks(for item: TodoItem) -> [OwnerAsk]? {
        var out: [OwnerAsk] = []
        if let ask = decisionAsk(for: item) {
            let safe = ask.risk == OwnerAskRisk.safe
            let risk = safe ? OwnerAskRisk.safe : OwnerAskRisk.open
            out.append(OwnerAsk(
                id: "todo:decision@\(ask.askedAt)",
                kind: OwnerAskKind.decision,
                home: OwnerAskHome.todo,
                round: ask.askedAt,
                text: ask.questionLine,
                recommend: ask.recommend,
                delivery: ask.delivery,
                chosen: ask.chosen,
                options: ask.options?.map {
                    OwnerAskOption(label: $0.label, leadsTo: $0.leadsTo,
                                   executionPermission: $0.executionPermission)
                },
                canWait: ask.isForBriefing ? true : nil,
                defaultAt: ask.defaultAction == "taken" ? ask.deadline : nil,
                risk: risk,
                lockscreen: safe ? OwnerAskLockscreen.answer : OwnerAskLockscreen.openOnly
            ))
        }
        if out.isEmpty, item.failedToStart, !item.isCancelled,
           !(item.origin ?? "").isEmpty, (item.supervision?.supervisor ?? "").isEmpty,
           let failed = item.doneAt ?? item.updatedAt {
            let stamp = retryStamp(failed)
            out.append(OwnerAsk(
                id: "todo:retry@\(stamp)",
                kind: OwnerAskKind.retry,
                home: OwnerAskHome.todo,
                risk: OwnerAskRisk.safe,
                lockscreen: OwnerAskLockscreen.answer
            ))
        }
        return out.isEmpty ? nil : out
    }

    nonisolated(unsafe) private static let retryStampFormat: ISO8601DateFormatter = {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return formatter
    }()

    private static func retryStamp(_ date: Date) -> String {
        retryStampFormat.string(from: date)
    }
}

nonisolated extension TodoBoardDue {
    /// Merge the due buckets of several Managers: each bucket keeps a deduplicated id list in encounter order, its
    /// counters add up, and the earliest next boundary and first known zone describe the merged board.
    static func merging(_ values: [TodoBoardDue?]) -> TodoBoardDue? {
        let present = values.compactMap { $0 }
        guard !present.isEmpty else { return nil }
        var order: [TodoBoardDueKey] = []
        var byKey: [TodoBoardDueKey: TodoBoardDueGroup] = [:]
        var boundaries: [(date: Date, raw: String)] = []
        var fallbackBoundary: String?
        var zone: String?
        for due in present {
            for group in due.groups {
                if var existing = byKey[group.key] {
                    var seen = Set(existing.todoIds.map(\.rawValue))
                    for id in group.todoIds where seen.insert(id.rawValue).inserted {
                        existing.todoIds.append(id)
                    }
                    existing.totalCount += group.totalCount
                    existing.visibleCount += group.visibleCount
                    byKey[group.key] = existing
                } else {
                    order.append(group.key)
                    byKey[group.key] = group
                }
            }
            if let raw = due.nextBoundary, !raw.isEmpty {
                if let date = JSON.parseDate(raw) {
                    boundaries.append((date, raw))
                } else if fallbackBoundary == nil {
                    fallbackBoundary = raw
                }
            }
            if zone == nil, let value = due.zone, !value.isEmpty {
                zone = value
            }
        }
        let nextBoundary: String? = boundaries.min { $0.date < $1.date }?.raw ?? fallbackBoundary
        let known = TodoBoardDueKey.all.filter { byKey[$0] != nil }
        let extras = order.filter { !TodoBoardDueKey.all.contains($0) }
        return TodoBoardDue(groups: (known + extras).compactMap { byKey[$0] }, nextBoundary: nextBoundary, zone: zone)
    }
}
