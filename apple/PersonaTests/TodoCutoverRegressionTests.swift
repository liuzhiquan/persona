import Foundation
import Testing
@testable import Persona
import PersonaWire

/// Regression coverage for the eleven review findings on the Apple Tasks/Personal cutover (#34745, #34278, #38491).
@Suite(.serialized)
@MainActor
struct TodoCutoverRegressionTests {
    private let coreRead = TaskRouteCapabilities.coreReadFeature
    private let writes = TaskRouteCapabilities.writeRoutesFeature
    private let summaryV2 = TaskRouteCapabilities.summaryV2Feature
    private let writeAckV2 = TaskRouteCapabilities.writeAckV2Feature
    private let personal = TaskRouteCapabilities.personalTodosFeature
    private let modules = TaskRouteCapabilities.modulesMarker

    private var features: Set<String> { [coreRead, writes, summaryV2, writeAckV2, personal, modules] }

    private func store(_ hub: FakeHub, cached: [TodoItem] = [],
                       interactions: @escaping @MainActor () -> [Interaction] = { [] }) -> TodoStore {
        var v1 = TodoStore.V1.on(features: TodoFeatures())
        v1.interactions = interactions
        return TodoStore(cachedTodos: cached, cacheWriter: nil, hubListChanged: {},
                         read: { try await $0.todos(etag: $1) },
                         v1: v1, pushes: .immediate)
    }

    private func taskSummary(_ id: String, title: String = "Ship", phase: String = "idle",
                             updatedAt: String = "2026-12-21T08:00:00Z", extra: String = "") -> String {
        let extraPart = extra.isEmpty ? "" : "," + extra
        return #"{"id":"\#(id)","manager":"work","title":"\#(title)","phase":"\#(phase)","updated_at":"\#(updatedAt)","created_at":"2026-12-20T08:00:00Z"\#(extraPart)}"#
    }

    private func taskList(_ rows: [String], next: String? = nil) -> String {
        let cursor = next.map { #","next_cursor":"\#($0)""# } ?? ""
        return #"{"tasks":[\#(rows.joined(separator: ","))],"counts":{"open":0,"closed":0,"needs_you":0}\#(cursor)}"#
    }

    // MARK: - P1 1: rich Core detail, refresh merge and bounded caching

    @Test func coreListDetailHydratesRichFieldsAndRefreshPreservesThem() async throws {
        let hub = FakeHub()
        hub.taskRouteFeatures = features
        hub.on("GET", "/api/v1/modules/personal-todos/items", json: #"{"items":[]}"#)
        var updated = "2026-12-21T08:00:00Z"
        var title = "Ship"
        var detailState = "needs_user"
        var detailCalls = 0
        hub.on("GET", "/api/v1/tasks") { _ in
            Data(self.taskList([self.taskSummary("t1", title: title, phase: "needs_you", updatedAt: updated,
                                                 extra: #""ask_pending":true"#)]).utf8)
        }
        hub.on("GET", "/api/v1/tasks/t1") { _ in
            detailCalls += 1
            let json = #"""
            {"task":{
              "id":"t1","manager":"work","title":"\#(title)","notes":"N","phase":"needs_you",
              "updated_at":"\#(updated)","created_at":"2026-12-20T08:00:00Z","ask_pending":true,
              "origin":"conv1","delivery":{"state":"pr","unblock":"user"},
              "check":{"verdict":"not_done","reason":"still working"},
              "agents":[{"machine_id":"m1","session_id":"s1","title":"Agent"}],
              "supervision":{"supervisor":"conv1","state":"\#(detailState)","done_when":["criterion"],
                             "updated_at":"2026-12-21T08:00:00Z"},
              "ask":{"outcome":"decide","verdict":"decide","recommend":"Go","question":"Which?",
                     "asked_at":"2026-12-21T08:00:00Z","risk":"safe",
                     "options":[{"label":"Go"},{"label":"Stop"}]}
            }}
            """#
            return Data(json.utf8)
        }
        let store = store(hub)
        defer { store.forget() }
        let api = hub.client

        await store.refresh(api: api)
        #expect(detailCalls == 1)
        let first = try #require(store.todo(id: "t1"))
        #expect(first.supervision?.supervisor == "conv1")
        #expect(first.agents.first?.sessionID == "s1")
        #expect(first.origin == "conv1")
        #expect(first.delivery?.state == "pr")
        #expect(first.check?.verdict == "not_done")
        #expect(store.taskFollowers == ["m1/s1"])
        #expect(store.views["t1"]?.section == .needsYou)
        #expect(store.views["t1"]?.asks?.first?.id == "todo:decision@2026-12-21T08:00:00Z")
        #expect(store.views["t1"]?.asks?.first?.risk == "safe")

        // Same updatedAt: the cached detail is kept, the new summary scalar is merged and rich fields survive.
        title = "Ship again"
        await store.refresh(api: api)
        #expect(detailCalls == 1)
        #expect(store.todo(id: "t1")?.title == "Ship again")
        #expect(store.todo(id: "t1")?.supervision?.supervisor == "conv1")
        #expect(store.todo(id: "t1")?.agents.first?.sessionID == "s1")

        // Changed updatedAt: fetch the detail again and replace rich fields.
        updated = "2026-12-22T08:00:00Z"
        detailState = "accepted"
        await store.refresh(api: api)
        #expect(detailCalls == 2)
        #expect(store.todo(id: "t1")?.supervision?.state == "accepted")
    }

    @Test func coreDetailFetchIsBoundedConcurrentAndCachedByVersion() async throws {
        let hub = FakeHub()
        hub.taskRouteFeatures = features
        hub.on("GET", "/api/v1/modules/personal-todos/items", json: #"{"items":[]}"#)
        let ids = (1...10).map { "t\($0)" }
        hub.on("GET", "/api/v1/tasks") { _ in
            Data(self.taskList(ids.map { self.taskSummary($0, phase: "working") }).utf8)
        }
        var active = 0
        var maxActive = 0
        var total = 0
        for id in ids {
            hub.onAsync("GET", "/api/v1/tasks/\(id)") { _ in
                active += 1
                total += 1
                maxActive = max(maxActive, active)
                try? await Task.sleep(for: .milliseconds(25))
                active -= 1
                return Data(#"""
                {"task":{"id":"\#(id)","manager":"work","title":"\#(id)","phase":"working",
                 "updated_at":"2026-12-21T08:00:00Z","created_at":"2026-12-20T08:00:00Z"}}
                """#.utf8)
            }
        }
        let store = store(hub)
        defer { store.forget() }
        let api = hub.client
        await store.refresh(api: api)
        #expect(total == 10)
        #expect(maxActive <= 4)
        #expect(maxActive > 1, "detail requests run concurrently in a bounded window")
        let detailRequests = hub.requests.filter { $0.path.hasPrefix("/api/v1/tasks/") }
        #expect(detailRequests.count == 10)

        await store.refresh(api: api)
        #expect(total == 10, "unchanged updatedAt rows are served from the detail cache")
    }

    @Test func detailFailureKeepsPreviouslyLoadedRichFields() async throws {
        let hub = FakeHub()
        hub.taskRouteFeatures = features
        hub.on("GET", "/api/v1/modules/personal-todos/items", json: #"{"items":[]}"#)
        var updated = "2026-12-21T08:00:00Z"
        var failDetail = false
        var detailCalls = 0
        hub.on("GET", "/api/v1/tasks") { _ in
            Data(self.taskList([self.taskSummary("t1", title: "Ship", phase: "needs_you", updatedAt: updated,
                                                 extra: #""ask_pending":true"#)]).utf8)
        }
        hub.on("GET", "/api/v1/tasks/t1") { _ in
            detailCalls += 1
            if failDetail { throw APIError(status: 503, message: "offline") }
            return Data(#"""
            {"task":{"id":"t1","manager":"work","title":"Ship","notes":"N","phase":"needs_you",
             "updated_at":"\#(updated)","created_at":"2026-12-20T08:00:00Z","ask_pending":true,
             "origin":"conv1","agents":[{"machine_id":"m1","session_id":"s1"}],
             "supervision":{"supervisor":"conv1","state":"needs_user","done_when":[],"updated_at":"2026-12-21T08:00:00Z"},
             "ask":{"outcome":"decide","verdict":"decide","asked_at":"2026-12-21T08:00:00Z","risk":"safe"}}}
            """#.utf8)
        }
        let store = store(hub)
        defer { store.forget() }
        let api = hub.client
        await store.refresh(api: api)
        #expect(store.todo(id: "t1")?.supervision?.supervisor == "conv1")
        #expect(store.views["t1"]?.asks?.first != nil)

        updated = "2026-12-22T08:00:00Z"
        failDetail = true
        await store.refresh(api: api)
        #expect(store.todo(id: "t1")?.updatedAt == JSON.parseDate(updated))
        #expect(store.todo(id: "t1")?.supervision?.supervisor == "conv1", "previous rich fields stay when detail fails")
        #expect(store.todo(id: "t1")?.agents.first?.sessionID == "s1")
        #expect(store.views["t1"]?.asks?.first != nil, "existing views are preserved, never cleared")

        await store.refresh(api: api)
        #expect(detailCalls == 3, "a 503 does not complete the changed version, so the next refresh retries")
        failDetail = false
        await store.refresh(api: api)
        #expect(detailCalls == 4, "the same version hydrates once the transient failure clears")
        #expect(store.todo(id: "t1")?.supervision?.supervisor == "conv1")
    }

    // MARK: - P1 2, P2 6: views and merged dual-domain counts

    @Test func coreViewsAreDerivedAndCountsUseMergedRowsAndViews() async throws {
        let hub = FakeHub()
        hub.taskRouteFeatures = features
        hub.on("GET", "/api/v1/tasks") { _ in
            let rows = [
                self.taskSummary("tw", phase: "working"),
                self.taskSummary("tn", phase: "needs_you", extra: #""ask_pending":true"#),
                self.taskSummary("tq", phase: "needs_you", extra: #""ask_pending":true,"quiet":true"#),
                self.taskSummary("tc", phase: "needs_you", extra: #""ask_pending":true"#),
                self.taskSummary("tape", phase: "waiting", extra: #""wait":{"kind":"date","reason":"later"}"#),
                self.taskSummary("tidea", phase: "idle"),
            ]
            return Data(self.taskList(rows).utf8)
        }
        hub.on("GET", "/api/v1/modules/personal-todos/items", json: #"""
            {"items":[{"id":"p1","title":"Milk"},{"id":"p2","title":"Done","done_at":"2026-12-21T08:00:00Z"}]}
            """#)
        hub.on("GET", "/api/v1/tasks/tw") { _ in Data(#"{"task":{"id":"tw","manager":"work","title":"tw","phase":"working","updated_at":"2026-12-21T08:00:00Z","created_at":"2026-12-20T08:00:00Z"}}"#.utf8) }
        hub.on("GET", "/api/v1/tasks/tn") { _ in Data(#"{"task":{"id":"tn","manager":"work","title":"tn","phase":"needs_you","updated_at":"2026-12-21T08:00:00Z","created_at":"2026-12-20T08:00:00Z","ask_pending":true,"ask":{"outcome":"decide","verdict":"decide","asked_at":"2026-12-21T08:00:00Z","risk":"safe","options":[{"label":"Yes"}]}}}"#.utf8) }
        hub.on("GET", "/api/v1/tasks/tq") { _ in Data(#"{"task":{"id":"tq","manager":"work","title":"tq","phase":"needs_you","quiet":true,"updated_at":"2026-12-21T08:00:00Z","created_at":"2026-12-20T08:00:00Z","ask_pending":true,"ask":{"outcome":"decide","verdict":"decide","asked_at":"2026-12-21T08:00:00Z","risk":"safe"}}}"#.utf8) }
        hub.on("GET", "/api/v1/tasks/tc") { _ in Data(#"{"task":{"id":"tc","manager":"work","title":"tc","phase":"needs_you","updated_at":"2026-12-21T08:00:00Z","created_at":"2026-12-20T08:00:00Z","ask_pending":true,"ask":{"outcome":"decide","verdict":"decide","asked_at":"2026-12-21T08:00:00Z","risk":"safe","for_briefing":true,"options":[{"label":"Later"}]}}}"#.utf8) }
        hub.on("GET", "/api/v1/tasks/tape") { _ in Data(#"{"task":{"id":"tape","manager":"work","title":"tape","phase":"waiting","updated_at":"2026-12-21T08:00:00Z","created_at":"2026-12-20T08:00:00Z","wait":{"kind":"date","reason":"later"}}}"#.utf8) }
        hub.on("GET", "/api/v1/tasks/tidea") { _ in Data(#"{"task":{"id":"tidea","manager":"work","title":"tidea","phase":"idle","updated_at":"2026-12-21T08:00:00Z","created_at":"2026-12-20T08:00:00Z"}}"#.utf8) }

        let store = store(hub)
        defer { store.forget() }
        await store.refresh(api: hub.client)

        #expect(store.views["tw"]?.section == .working)
        #expect(store.views["tn"]?.section == .needsYou)
        #expect(store.views["tn"]?.asks?.first?.kind == OwnerAskKind.decision)
        #expect(store.views["tq"]?.section == .needsYou)
        #expect(store.views["tc"]?.section == .canWait)
        #expect(store.views["tape"]?.section == .waiting)
        #expect(store.views["tidea"]?.section == .todo)

        let counts = store.countsSource.counts
        #expect(counts.open == 7, "six active Core tasks plus one open personal item")
        #expect(counts.needsYou == 1, "quiet and can-wait rows are excluded from Needs You")
        #expect(counts.inProgress == 2, "working and waiting rows")
        #expect(counts.sections[.working] == 1)
        #expect(counts.sections[.waiting] == 1)
        #expect(counts.sections[.needsYou] == 2)
        #expect(counts.sections[.canWait] == 1)
        #expect(counts.sections[.todo] == 2, "idle Core task plus the open personal item")
        #expect(counts.sections[.done] == 1)

        let previous = TodoSummary(phase: .working, section: .working, reason: .rest,
                                   line: TodoLine(key: "working"), rank: 7,
                                   inactive: "2026-12-20T08:00:00Z",
                                   steps: TodoStepCount(done: 1, total: 3))
        var item = TodoItem(id: "tw", title: "tw")
        item.itemType = .task
        item.corePhase = "working"
        let view = CoreTaskViewBuilder.view(for: item, previous: previous)
        #expect(view.line?.key == "working" && view.rank == 7 && view.steps?.total == 3)
        #expect(view.inactive == "2026-12-20T08:00:00Z")
    }

    @Test func unchangedRowKeepsItsCachedViewWhenTheNextReadCarriesNone() async {
        let row = TodoItem(id: "p1", title: "Milk")
        let kept = TodoSummary(phase: .todo, section: .todo, reason: .rest,
                               line: TodoLine(key: "custom"), rank: 2)
        var answers = [TodosPage(list: [row], views: ["p1": kept], etag: "e1"),
                       TodosPage(list: [row], views: [:], etag: "e2")]
        let store = TodoStore(cachedTodos: [], cacheWriter: nil, hubListChanged: {},
                              read: { _, _ in answers.removeFirst() },
                              v1: .on(features: TodoFeatures()), pushes: .immediate)
        defer { store.forget() }
        let api = FakeHub().client
        await store.refresh(api: api)
        #expect(store.views["p1"]?.line?.key == "custom")
        await store.refresh(api: api)
        #expect(store.views["p1"]?.line?.key == "custom", "an empty incoming view map does not erase a cached view")
    }

    // MARK: - P1 3 & 4: owner rows opt-in, honoring header fallback and cursor paging

    @Test func coreListRequestsOwnerRowsAndPagesThroughCursor() async throws {
        let hub = FakeHub()
        hub.taskRouteFeatures = [coreRead, modules]
        hub.on("GET", "/api/v1/tasks") { req in
            if let cursor = req.query["cursor"] {
                #expect(cursor == "c2")
                return Data(self.taskList([self.taskSummary("t2", phase: "done"),
                                           self.taskSummary("t3", phase: "cancelled")]).utf8)
            }
            return Data(self.taskList([self.taskSummary("t1", phase: "working")], next: "c2").utf8)
        }
        let page = try await hub.client.todos(etag: nil)
        #expect(page.list?.map(\.id) == ["t1", "t2", "t3"])
        #expect(page.views.count == 3)
        let reads = hub.sent("GET", "/api/v1/tasks")
        #expect(reads.count == 2)
        #expect(reads.allSatisfy { $0.query["include"] == "owner_rows" })
        #expect(reads[0].query["cursor"] == nil && reads[1].query["cursor"] == "c2")
        #expect(hub.sent("GET", "/api/v1/todos").isEmpty)
    }

    @Test func repeatedCursorStopsWithBoundedRequestCount() async throws {
        let hub = FakeHub()
        hub.taskRouteFeatures = [coreRead, modules]
        hub.on("GET", "/api/v1/tasks") { _ in
            Data(self.taskList([self.taskSummary("t1", phase: "working")], next: "same").utf8)
        }
        await #expect(throws: APIError.self) { _ = try await hub.client.todos(etag: nil) }
        #expect(hub.sent("GET", "/api/v1/tasks").count == 2, "a repeated cursor is rejected instead of looping")
    }

    @Test func olderHubWithoutOwnerRowsHonorHeaderFallsBackToCompleteLegacyLedger() async throws {
        let hub = FakeHub()
        hub.taskRouteFeatures = [coreRead]
        hub.honorsTaskOwnerRows = false
        hub.on("GET", "/api/v1/tasks", json: #"{"tasks":[{"id":"partial","title":"Partial"}],"counts":{"open":1,"closed":0,"needs_you":0}}"#)
        hub.on("GET", "/api/v1/todos", json: #"{"todos":[{"id":"legacy","title":"Complete"}],"counts":{"open":1,"needs_you":0,"in_progress":1,"sections":{}}}"#)
        let page = try await hub.client.todos(etag: nil)
        #expect(page.list?.map(\.id) == ["legacy"])
        #expect(hub.sent("GET", "/api/v1/tasks").count == 1)
        #expect(hub.sent("GET", "/api/v1/todos").count == 1)
    }

    // MARK: - P1 5 & P2 7: domain guards for Someday and project edits

    @Test func somedayRoutesPersonalOnlyAndCoreTaskRefusesWithoutNetwork() async throws {
        let hub = FakeHub()
        hub.taskRouteFeatures = features
        hub.on("PUT", "/api/v1/modules/personal-todos/items/p1/someday", json: #"{"item":{"id":"p1","title":"Milk"}}"#)
        let api = hub.client
        do {
            _ = try await api.setSomeday(id: "t1", until: nil, domain: .task)
            Issue.record("Core task Someday must be refused locally")
        } catch let error as TodoDomainUnsupportedError {
            #expect(error.code == "task_someday_unsupported")
        }
        #expect(hub.requests.isEmpty, "no personal-todos request is sent for a Core task")
        _ = try await api.setSomeday(id: "p1", until: nil, domain: .personal)
        #expect(hub.sent("PUT", "/api/v1/modules/personal-todos/items/p1/someday").count == 1)

        var taskRow = TodoItem(id: "t1", title: "Ship")
        taskRow.itemType = .task
        taskRow.corePhase = "idle"
        var personalRow = TodoItem(id: "p1", title: "Milk")
        personalRow.itemType = .personal
        let store = TodoStore(cachedTodos: [taskRow, personalRow], cacheWriter: nil, hubListChanged: {},
                              read: { _, _ in TodosPage(list: [taskRow, personalRow]) },
                              v1: .on(features: TodoFeatures()), pushes: .immediate)
        defer { store.forget() }
        await #expect(throws: TodoDomainUnsupportedError.self) {
            try await store.setSomeday(id: "t1", until: nil, api: api)
        }
        await #expect(throws: TodoDomainUnsupportedError.self) {
            _ = try await store.write(.someday(true), todo: "t1", manager: nil, opID: UUID(), api: api)
        }
        #expect(hub.sent("PUT", "/api/v1/todos/t1/someday").isEmpty)
    }

    @Test func personalRowsHideProjectAndSomedayGuardsMatchDomain() async throws {
        var taskItem = TodoItem(id: "t1", title: "Ship")
        taskItem.itemType = .task
        taskItem.corePhase = "idle"
        taskItem.usesLegacyTodoRoutes = false
        var personalItem = TodoItem(id: "p1", title: "Milk")
        personalItem.itemType = .personal
        personalItem.usesLegacyTodoRoutes = false
        #expect(taskItem.allowsProjectEdit && !taskItem.allowsSomedayAction)
        #expect(!personalItem.allowsProjectEdit && personalItem.allowsSomedayAction)

        let taskFiled = TodoFiled(id: "t1", manager: nil, section: .todo, closed: false, rank: 0, inactive: false,
                                  byView: true, quiet: false, partOf: nil, project: "kb", asks: [])
        let personalFiled = TodoFiled(id: "p1", manager: nil, section: .todo, closed: false, rank: 0, inactive: false,
                                      byView: true, quiet: false, partOf: nil, project: nil, asks: [])
        let taskContent = TodoRowContentLogic.content(taskFiled, item: taskItem,
                                                      view: CoreTaskViewBuilder.view(for: taskItem), now: .now)
        let personalContent = TodoRowContentLogic.content(personalFiled, item: personalItem, view: nil, now: .now)
        #expect(taskContent.projectEditable && !taskContent.somedayAllowed)
        #expect(!TodoRowActionList.menu(taskContent).contains(.someday))
        #expect(TodoRowActionList.menu(taskContent).contains(.project))
        #expect(!TodoRowActionList.swipe(taskContent).contains(.someday))
        #expect(!personalContent.projectEditable && personalContent.somedayAllowed)
        #expect(!TodoRowActionList.menu(personalContent).contains(.project))
        #expect(TodoRowActionList.menu(personalContent).contains(.someday))
        #expect(TodoRowActionList.swipe(personalContent).contains(.someday))

        let hub = FakeHub()
        hub.taskRouteFeatures = features
        let store = TodoStore(cachedTodos: [personalItem], cacheWriter: nil, hubListChanged: {},
                              read: { _, _ in TodosPage(list: [personalItem]) },
                              v1: .on(features: TodoFeatures()), pushes: .immediate)
        defer { store.forget() }
        let refile = store.refile("p1", project: "kb", api: hub.client)
        let refused = await refile.value
        #expect(!refused)
        #expect(store.todo(id: "p1")?.project == nil)
        #expect(hub.requests.isEmpty)
    }

    // MARK: - P2 8: Personal read failures never wipe rows

    @Test func personalFetchFailureKeepsPreviousPersonalRows() async throws {
        let hub = FakeHub()
        hub.taskRouteFeatures = features
        var failPersonal = false
        hub.on("GET", "/api/v1/tasks") { _ in
            Data(self.taskList([self.taskSummary("t1", phase: "done")]).utf8)
        }
        hub.on("GET", "/api/v1/modules/personal-todos/items") { _ in
            if failPersonal { throw APIError(status: 503, message: "assistant offline") }
            return Data(#"{"items":[{"id":"p1","title":"Milk"}]}"#.utf8)
        }
        let store = store(hub)
        defer { store.forget() }
        let api = hub.client
        await store.refresh(api: api)
        #expect(store.todos.map(\.id) == ["t1", "p1"])

        failPersonal = true
        await store.refresh(api: api, afterCurrent: true)
        #expect(store.todos.map(\.id) == ["t1", "p1"], "a failed Personal read keeps the old snapshot")
        #expect(store.todo(id: "p1")?.title == "Milk")
    }

    @Test func partialManagerPersonalFailureKeepsOldSnapshot() async throws {
        let hub = FakeHub()
        hub.taskRouteManagers = ["home": TaskRouteFeatures(features), "work": TaskRouteFeatures(features)]
        hub.taskRouteDefaultManager = "home"
        var failWork = false
        hub.on("GET", "/api/v1/tasks") { _ in Data(self.taskList([]).utf8) }
        hub.on("GET", "/api/v1/modules/personal-todos/items") { req in
            if req.headers[APIClient.managerHeader] == "work" {
                if failWork { throw APIError(status: 503, message: "work manager offline") }
                return Data(#"{"items":[{"id":"pw","title":"Work"}]}"#.utf8)
            }
            return Data(#"{"items":[{"id":"ph","title":"Home"}]}"#.utf8)
        }
        let store = store(hub)
        defer { store.forget() }
        let api = hub.client
        await store.refresh(api: api)
        #expect(Set(store.todos.map(\.id)) == ["ph", "pw"])

        failWork = true
        await store.refresh(api: api, afterCurrent: true)
        #expect(Set(store.todos.map(\.id)) == ["ph", "pw"])
        #expect(store.error != nil)
    }

    // MARK: - P2 9: Core write receipts fold onto the loaded row

    @Test func coreWriteReceiptMergesScalarsAndPreservesRichFieldsAndViews() async throws {
        var previous = TodoItem(id: "t1", title: "Old", notes: "old", origin: "conv1",
                                agents: [.init(machineID: "m1", sessionID: "s1", title: "Agent")],
                                supervision: TaskSupervision(supervisor: "conv1", state: "needs_user"),
                                ask: TodoAsk(outcome: "decide", verdict: "decide", askedAt: "2026-12-21T08:00:00Z"),
                                delivery: TodoDelivery(state: "pr"), check: TodoCheck(verdict: "not_done", reason: "r"))
        previous.itemType = .task
        let written = try JSONDecoder().decode(CoreTaskWrittenWire.self, from: Data(#"""
            {"id":"t1","manager":"work","title":"New","notes":"","created_at":"2026-12-20T08:00:00Z",
             "updated_at":"2026-12-22T08:00:00Z","done_at":"2026-12-22T08:00:00Z","quiet":false,
             "project":"kb","priority":"high"}
            """#.utf8))
        let merged = previous.mergingCoreWrite(written.todo(), routes: TaskRouteFeatures(features))
        #expect(merged.title == "New" && merged.notes == nil && merged.doneAt != nil)
        #expect(merged.project == "kb" && merged.priority == "high" && merged.manager == "work")
        #expect(merged.agents.first?.sessionID == "s1")
        #expect(merged.supervision?.supervisor == "conv1")
        #expect(merged.ask?.askedAt == "2026-12-21T08:00:00Z")
        #expect(merged.delivery?.state == "pr" && merged.check?.verdict == "not_done")
        #expect(merged.origin == "conv1")
        #expect(!merged.coreWriteReceipt)

        let hub = FakeHub()
        hub.taskRouteFeatures = features
        hub.on("GET", "/api/v1/modules/personal-todos/items", json: #"{"items":[]}"#)
        hub.on("GET", "/api/v1/tasks") { _ in
            Data(self.taskList([self.taskSummary("t2", phase: "needs_you",
                                                 extra: #""ask_pending":true"#)]).utf8)
        }
        hub.on("GET", "/api/v1/tasks/t2") { _ in Data(#"""
            {"task":{"id":"t2","manager":"work","title":"Ship","phase":"needs_you",
             "updated_at":"2026-12-21T08:00:00Z","created_at":"2026-12-20T08:00:00Z","ask_pending":true,
             "origin":"conv1","agents":[{"machine_id":"m1","session_id":"s1"}],
             "supervision":{"supervisor":"conv1","state":"needs_user","done_when":[],"updated_at":"2026-12-21T08:00:00Z"}}}
            """#.utf8) }
        hub.on("PATCH", "/api/v1/tasks/t2", json: #"""
            {"task":{"id":"t2","manager":"work","title":"Ship","notes":"","created_at":"2026-12-20T08:00:00Z",
             "updated_at":"2026-12-22T08:00:00Z","done_at":"2026-12-22T08:00:00Z","quiet":false}}
            """#)
        let store = self.store(hub)
        defer { store.forget() }
        let api = hub.client
        await store.refresh(api: api)
        let before = try #require(store.todo(id: "t2"))
        let viewsBefore = store.views
        _ = await store.toggleDone(before, done: true, api: api).value
        let after = try #require(store.todo(id: "t2"))
        #expect(after.doneAt != nil && after.title == "Ship")
        #expect(after.supervision?.supervisor == "conv1")
        #expect(after.agents.first?.sessionID == "s1")
        #expect(after.origin == "conv1")
        #expect(store.views == viewsBefore, "write receipt keeps existing views")
    }

    // MARK: - P2 10: due buckets merge across Managers

    @Test func dueBucketsMergeAcrossManagers() async throws {
        let hub = FakeHub()
        hub.taskRouteManagers = ["home": TaskRouteFeatures(features), "work": TaskRouteFeatures(features)]
        hub.taskRouteDefaultManager = "home"
        hub.on("GET", "/api/v1/tasks") { _ in Data(self.taskList([]).utf8) }
        hub.on("GET", "/api/v1/modules/personal-todos/items") { req in
            if req.headers[APIClient.managerHeader] == "work" {
                return Data(#"""
                {"items":[{"id":"pw","title":"Work"}],
                 "due":{"groups":[
                   {"key":"overdue","total_count":2,"visible_count":2,"todo_ids":["shared","b"]},
                   {"key":"due_today","total_count":1,"visible_count":1,"todo_ids":["d"]}],
                   "next_boundary":"2026-12-25T00:00:00+08:00","zone":"Asia/Shanghai"}}
                """#.utf8)
            }
            return Data(#"""
            {"items":[{"id":"ph","title":"Home"}],
             "due":{"groups":[
               {"key":"overdue","total_count":1,"visible_count":1,"todo_ids":["a","shared"]},
               {"key":"later","total_count":1,"visible_count":1,"todo_ids":["c"]}],
               "next_boundary":"2026-12-26T00:00:00+08:00","zone":"Asia/Shanghai"}}
            """#.utf8)
        }
        let page = try await hub.client.todos(etag: nil)
        let due = try #require(page.due)
        #expect(due.groups.map(\.key) == [.overdue, .dueToday, .later])
        #expect(due.groups[0].todoIds.map(\.rawValue) == ["a", "shared", "b"])
        #expect(due.groups[0].totalCount == 3 && due.groups[0].visibleCount == 3)
        #expect(due.groups[1].todoIds.map(\.rawValue) == ["d"])
        #expect(due.groups[2].todoIds.map(\.rawValue) == ["c"])
        #expect(due.nextBoundary == "2026-12-25T00:00:00+08:00")
        #expect(due.zone == "Asia/Shanghai")
        #expect(page.list?.first { $0.id == "ph" }?.manager == "home")
        #expect(page.list?.first { $0.id == "pw" }?.manager == "work")
    }

    // MARK: - Review follow-up: authoritative asks, runtime cards and rolling upgrades

    @Test func omittedAskPendingClearsResolvedSummaryAndDetailAsks() throws {
        var previous = TodoItem(id: "t1", title: "Ship",
                                ask: TodoAsk(outcome: "decide", verdict: "decide",
                                             askedAt: "2026-12-21T08:00:00Z"))
        previous.corePhase = "needs_you"
        previous.askPending = true
        let oldDecision = OwnerAsk(id: "todo:decision@old", kind: OwnerAskKind.decision, home: OwnerAskHome.todo)
        let oldRetry = OwnerAsk(id: "todo:retry@old", kind: OwnerAskKind.retry, home: OwnerAskHome.todo)
        let oldView = TodoSummary(phase: .needsYou, section: .needsYou, reason: .agentAsks,
                                  line: TodoLine(key: TodoLineKey.agentAsks.rawValue),
                                  asks: [oldDecision, oldRetry])

        let summaryWire = try JSONDecoder().decode(CoreTaskSummaryWire.self, from: Data(
            taskSummary("t1", phase: "idle").utf8))
        let summary = previous.mergingCoreSummary(summaryWire.todo(), routes: TaskRouteFeatures(features))
        #expect(summary.askPending == false)
        #expect(summary.ask == nil)
        let summaryView = CoreTaskViewBuilder.view(for: summary, previous: oldView)
        #expect(summaryView.section == .todo)
        #expect(summaryView.asks == nil)
        #expect(summaryView.line?.key != TodoLineKey.agentAsks.rawValue)

        var detail = TodoItem(id: "t1", title: "Ship")
        detail.corePhase = "idle"
        let detailed = previous.mergingCoreDetail(detail, routes: TaskRouteFeatures(features))
        #expect(detailed.askPending == false)
        #expect(detailed.ask == nil)
        let detailView = CoreTaskViewBuilder.view(for: detailed, previous: oldView)
        #expect(detailView.section == .todo)
        #expect(detailView.asks == nil)
    }

    @Test func runtimeInteractionsRestoreColdStartAsksAndDisappearImmediately() async throws {
        let hub = FakeHub()
        hub.taskRouteFeatures = features
        hub.on("GET", "/api/v1/modules/personal-todos/items", json: #"{"items":[]}"#)
        hub.on("GET", "/api/v1/tasks") { _ in
            Data(self.taskList([self.taskSummary("t1", phase: "idle")]).utf8)
        }
        hub.on("GET", "/api/v1/tasks/t1", json: #"""
            {"task":{"id":"t1","manager":"work","title":"Ship","phase":"idle",
             "updated_at":"2026-12-21T08:00:00Z","created_at":"2026-12-20T08:00:00Z",
             "agents":[{"machine_id":"m1","session_id":"s1","title":"Agent"}]}}
            """#)
        var cards: [Interaction] = []
        let store = store(hub, interactions: { cards })
        defer { store.forget() }

        var question = Interaction(id: "ix-q", machineID: "m1", sessionID: "s1", kind: .question)
        question.questions = [Question(question: "Which option?", header: nil, multiSelect: false, options: [])]
        cards = [question]
        await store.refresh(api: hub.client)
        let cold = try #require(store.views["t1"])
        #expect(cold.section == .needsYou)
        #expect(cold.reason == .agentAsks)
        #expect(cold.asks?.count == 1)
        #expect(cold.asks?.first?.kind == OwnerAskKind.question)
        #expect(cold.asks?.first?.home == OwnerAskHome.run)
        #expect(cold.asks?.first?.interaction?.rawValue == "ix-q")
        #expect(cold.asks?.first?.run?.sessionId.rawValue == "s1")

        cards = []
        store.refreshRuntimeInteractions()
        #expect(store.views["t1"]?.section == .todo)
        #expect(store.views["t1"]?.asks == nil, "a resolved run card is not copied from the previous view")

        cards = [Interaction(id: "ix-tool", machineID: "m1", sessionID: "s1", kind: .permission,
                             toolName: "Bash", summary: "Run tests")]
        store.refreshRuntimeInteractions()
        let approval = try #require(store.views["t1"])
        #expect(approval.section == .needsYou)
        #expect(approval.asks?.first?.kind == OwnerAskKind.tool)
        #expect(approval.asks?.first?.interaction?.rawValue == "ix-tool")
        #expect(approval.line?.key == TodoLineKey.agentAsks.rawValue)

        cards = []
        store.refreshRuntimeInteractions()
        #expect(store.views["t1"]?.asks == nil)
        #expect(store.countsSource.counts.sections[.needsYou] == 0)
    }

    @Test func failedCoreDetailVersionIsRetriedAndMissingRowIsCached() async throws {
        let hub = FakeHub()
        hub.taskRouteFeatures = features
        hub.on("GET", "/api/v1/modules/personal-todos/items", json: #"{"items":[]}"#)
        var detailCalls = 0
        hub.on("GET", "/api/v1/tasks") { _ in
            Data(self.taskList([self.taskSummary("gone", phase: "idle")]).utf8)
        }
        hub.on("GET", "/api/v1/tasks/gone") { _ in
            detailCalls += 1
            throw APIError(status: 404, message: "the task is gone")
        }
        let store = store(hub)
        defer { store.forget() }
        await store.refresh(api: hub.client)
        #expect(detailCalls == 1)
        await store.refresh(api: hub.client)
        #expect(detailCalls == 1, "a definitive missing-row 404 negative-caches this version")
    }

    @Test func summaryV2AndWriteAckV2CapabilitiesGateOptionalScalars() throws {
        let oldRoutes = TaskRouteFeatures([coreRead, writes])
        let modern = TaskRouteFeatures(features)
        var previous = TodoItem(id: "t1", title: "Ship")
        previous.cancelledAt = Date(timeIntervalSince1970: 200)
        previous.dueAt = Date(timeIntervalSince1970: 100)
        previous.priority = "high"
        previous.project = "kb"
        previous.quiet = true
        previous.corePhase = "idle"

        let summaryWire = try JSONDecoder().decode(CoreTaskSummaryWire.self, from: Data(
            taskSummary("t1", phase: "idle").utf8))
        let oldSummary = previous.mergingCoreSummary(summaryWire.todo(), routes: oldRoutes)
        #expect(oldSummary.quiet == true && oldSummary.priority == "high")
        let modernSummary = previous.mergingCoreSummary(summaryWire.todo(), routes: modern)
        #expect(modernSummary.quiet == false && modernSummary.priority == nil)

        let writtenWire = try JSONDecoder().decode(CoreTaskWrittenWire.self, from: Data(#"""
            {"id":"t1","title":"Ship","updated_at":"2026-12-22T08:00:00Z","quiet":false}
            """#.utf8))
        let oldWrite = previous.mergingCoreWrite(writtenWire.todo(), routes: oldRoutes)
        #expect(oldWrite.cancelledAt == previous.cancelledAt)
        #expect(oldWrite.dueAt == previous.dueAt)
        #expect(oldWrite.priority == "high" && oldWrite.project == "kb")
        let modernWrite = previous.mergingCoreWrite(writtenWire.todo(), routes: modern)
        #expect(modernWrite.cancelledAt == nil && modernWrite.dueAt == nil)
        #expect(modernWrite.priority == nil && modernWrite.project == nil)
    }

    @Test func firstCoreSummaryAndDetailKeepLegacyOnlyMetadata() async throws {
        let hub = FakeHub()
        hub.taskRouteFeatures = features
        hub.on("GET", "/api/v1/modules/personal-todos/items", json: #"{"items":[]}"#)
        hub.on("GET", "/api/v1/tasks") { _ in
            Data(self.taskList([self.taskSummary("t1", phase: "idle")]).utf8)
        }
        hub.on("GET", "/api/v1/tasks/t1", json: #"""
            {"task":{"id":"t1","manager":"work","title":"Ship","phase":"idle",
             "updated_at":"2026-12-21T08:00:00Z","created_at":"2026-12-20T08:00:00Z",
             "origin":"conv1","agents":[]}}
            """#)
        var legacy = TodoItem(id: "t1", title: "Ship", origin: "conv1",
                              prURL: "https://example.invalid/pr/1",
                              prStatus: TodoPRStatus(url: "https://example.invalid/pr/1", state: "open"),
                              lineage: [TodoLineageStep(todoID: "parent", title: "Parent")],
                              partOf: "parent")
        legacy.itemType = .task
        legacy.corePhase = nil
        let store = store(hub, cached: [legacy])
        defer { store.forget() }

        await store.refresh(api: hub.client)
        let merged = try #require(store.todo(id: "t1"))
        #expect(merged.lineage?.first?.todoID == "parent")
        #expect(merged.partOf == "parent")
        #expect(merged.prStatus?.state == "open")
        #expect(merged.prURL == "https://example.invalid/pr/1")
        #expect(merged.origin == "conv1")
    }

    @Test func legacyHubKeepsProjectAndSomedayActionsAndWireFields() async throws {
        var task = TodoItem(id: "t1", title: "Ship")
        task.itemType = .task
        task.usesLegacyTodoRoutes = true
        var personal = TodoItem(id: "p1", title: "Milk")
        personal.itemType = .personal
        personal.usesLegacyTodoRoutes = true
        #expect(task.allowsProjectEdit && task.allowsSomedayAction)
        #expect(personal.allowsProjectEdit && personal.allowsSomedayAction)

        let hub = FakeHub()
        hub.taskRouteFeatures = []
        var sawProject = false
        hub.on("PATCH", "/api/v1/todos/p1") { request in
            let body = try JSONSerialization.jsonObject(with: request.body ?? Data()) as? [String: Any]
            sawProject = body?["project"] as? String == "kb"
            return Data(#"{"todo":{"id":"p1","title":"Milk","project":"kb"}}"#.utf8)
        }
        _ = try await hub.client.updateTodoPlan(id: "p1", .init(project: "kb"), domain: .personal)
        #expect(sawProject, "the legacy personal PATCH keeps accepting project")

        hub.on("PUT", "/api/v1/todos/t1/someday", json: #"{"todo":{"id":"t1","title":"Ship"}}"#)
        _ = try await hub.client.setSomeday(id: "t1", until: nil, domain: .task)
        #expect(hub.sent("PUT", "/api/v1/todos/t1/someday").count == 1)
        #expect(hub.sent("PUT", "/api/v1/modules/personal-todos/items/t1/someday").isEmpty)
    }

    @Test func deferredCoreTaskStaysInSomedayAndCanClearThroughLegacyRoute() async throws {
        let now = Date(timeIntervalSince1970: 1_800_000_000)
        var task = TodoItem(id: "t1", title: "Ship",
                            somedayUntil: now.addingTimeInterval(86_400))
        task.itemType = .task
        task.corePhase = "idle"
        task.usesLegacyTodoRoutes = false
        #expect(task.allowsSomedayAction)
        #expect(!task.canSetSomeday, "only clearing the existing deferral is allowed")
        let view = CoreTaskViewBuilder.view(for: task, now: now)
        #expect(view.phase == .someday && view.section == .someday && view.reason == .deferred)

        let hub = FakeHub()
        hub.taskRouteFeatures = features
        hub.on("DELETE", "/api/v1/todos/t1/someday", json: #"{"todo":{"id":"t1","title":"Ship"}}"#)
        let cleared = try await hub.client.clearSomeday(id: "t1", domain: .task)
        #expect(cleared.somedayUntil == nil)
        #expect(hub.sent("DELETE", "/api/v1/todos/t1/someday").count == 1)
        #expect(hub.sent("DELETE", "/api/v1/modules/personal-todos/items/t1/someday").isEmpty)
    }
}
