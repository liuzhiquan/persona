package persona.core.hub

import kotlinx.serialization.json.jsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Test
import persona.core.contracts.JsonCodec
import persona.core.contracts.Todo
import persona.core.contracts.TodoAgent
import persona.core.contracts.TodoAsk
import persona.core.contracts.generated.OwnerAsk
import persona.core.contracts.generated.TodoBoardDue
import persona.core.contracts.generated.TodoBoardDueGroup
import persona.core.contracts.generated.TodoBoardDueKey
import persona.core.contracts.generated.TodoListSection
import persona.core.contracts.generated.TodoPhase
import persona.core.contracts.generated.TodoSummary
import persona.core.contracts.generated.TodoID

class TaskDomainSupportTest {
    private fun raw(json: String) = JsonCodec.parseToJsonElement(json).jsonObject

    private fun richRow(id: String = "t1") = Todo(
        id = id,
        title = "old title",
        notes = "keep notes",
        doneAt = "2026-12-01T00:00:00Z",
        doneBy = "cancelled",
        doneReason = "old cancellation",
        cancelledReason = "old cancellation",
        dueAt = "2026-12-03T00:00:00Z",
        project = "old-project",
        priority = "high",
        quiet = true,
        directionId = "dir-old",
        effectiveDirectionId = "dir-effective-old",
        somedayUntil = "2026-12-30T00:00:00Z",
        agents = listOf(TodoAgent(machineId = "m1", sessionId = "s1", title = "Agent")),
        ask = TodoAsk(askedAt = "2026-12-02T00:00:00Z", question = "Continue?"),
        view = TodoSummary(
            phase = TodoPhase.NeedsYou,
            section = TodoListSection.NeedsYou,
            rank = 17,
            asks = listOf(OwnerAsk(id = "ask-1", kind = "decision", home = "todo")),
        ),
        after = listOf("t0"),
    )

    @Test fun summaryFoldsScalarsWithoutErasingRichFields() {
        val previous = richRow()
        val wire = CoreTaskRowWire(
            id = "t1",
            manager = "work",
            title = "new title",
            phase = "needs_you",
            doneAt = null,
            dueAt = null,
            project = null,
            priority = "normal",
            quiet = false,
            effectiveDirectionId = null,
        )

        val merged = wire.mergeInto(previous, "work")

        assertEquals("new title", merged.title)
        assertEquals("work", merged.manager)
        assertEquals("task", merged.itemType)
        assertNull(merged.doneAt)
        assertNull(merged.doneBy)
        assertNull(merged.doneReason)
        assertNull(merged.cancelledReason)
        assertNull(merged.dueAt)
        assertNull(merged.project)
        assertNull(merged.priority)
        assertNull(merged.effectiveDirectionId)
        assertEquals("dir-old", merged.directionId)
        assertEquals(previous.agents, merged.agents)
        assertSame(previous.ask, merged.ask)
        assertEquals(17, merged.view?.rank)
        assertEquals("ask-1", merged.view?.asks?.single()?.id)
        assertEquals(listOf("t0"), merged.after)
    }

    @Test fun summaryAskPendingFalseClearsOnlyTheOpenAsk() {
        val previous = richRow()
        val merged = CoreTaskRowWire(id = "t1", phase = "working", askPending = false)
            .mergeInto(previous, null)

        assertNull(merged.ask)
        assertNull(merged.view?.asks)
        assertEquals(TodoListSection.Working, merged.view?.section)
    }

    @Test fun pendingReviewIsJustFinishedAndSomedaySurvivesASummaryRefresh() {
        val review = CoreTaskRowWire(id = "review", phase = "pending_review")
            .mergeInto(null, null)
        assertEquals(TodoPhase.Ready, review.view?.phase)
        assertEquals(TodoListSection.JustFinished, review.view?.section)

        val somedayPrevious = Todo(
            id = "later",
            somedayUntil = "2026-12-30T00:00:00Z",
            view = TodoSummary(phase = TodoPhase.Todo, section = TodoListSection.Todo),
        )
        val someday = CoreTaskRowWire(id = "later", phase = "idle")
            .mergeInto(somedayPrevious, null)
        assertEquals(TodoListSection.Someday, someday.view?.section)
    }

    @Test fun writeReceiptPreservesRichStateAndClearsAuthoritativeScalars() {
        val previous = richRow()
        val receipt = raw("""{"id":"t1","title":"written","notes":"written notes","quiet":false}""")

        val merged = mergeTodoWrite(previous, receipt, "t1", "work")

        assertEquals("written", merged.title)
        assertEquals("written notes", merged.notes)
        assertEquals("work", merged.manager)
        assertEquals(previous.agents, merged.agents)
        assertEquals(previous.ask, merged.ask)
        assertEquals(17, merged.view?.rank)
        assertEquals("ask-1", merged.view?.asks?.single()?.id)
        assertNull(merged.doneAt)
        assertNull(merged.doneBy)
        assertNull(merged.doneReason)
        assertNull(merged.cancelledReason)
        assertNull(merged.cancelledAt)
        assertNull(merged.dueAt)
        assertNull(merged.project)
        assertNull(merged.priority)
    }

    @Test fun detailFoldKeepsUnsentViewAndDirectionState() {
        val previous = richRow()
        val detail = raw("""{
            "id":"t1","title":"detail","notes":"detail notes","phase":"working",
            "updated_at":"2026-12-22T00:00:00Z"
        }""")

        val merged = requireNotNull(mergeCoreTaskDetail(previous, detail, "work"))

        assertEquals("detail notes", merged.notes)
        assertEquals(17, merged.view?.rank)
        assertEquals("ask-1", merged.view?.asks?.single()?.id)
        assertEquals("dir-old", merged.directionId)
        assertEquals("dir-effective-old", merged.effectiveDirectionId)
        assertEquals("2026-12-30T00:00:00Z", merged.somedayUntil)
        assertEquals(listOf("t0"), merged.after)
    }

    @Test fun mergedCountsCoverBothDomainsQuietCanWaitSomedayAndCarriedSteps() {
        val rows = listOf(
            Todo(id = "parent", view = view(TodoListSection.Working)),
            Todo(id = "child", partOf = "parent", view = view(TodoListSection.Todo)),
            Todo(id = "needs", view = view(TodoListSection.NeedsYou)),
            Todo(id = "quiet-needs", quiet = true, view = view(TodoListSection.NeedsYou)),
            Todo(id = "can-wait", view = view(TodoListSection.CanWait)),
            Todo(
                id = "someday",
                somedayUntil = "2026-12-30T00:00:00Z",
                view = view(TodoListSection.Todo),
            ),
            Todo(id = "working", view = view(TodoListSection.Working)),
            Todo(id = "waiting", view = view(TodoListSection.Waiting)),
            Todo(
                id = "just-finished",
                doneAt = "2026-12-21T00:00:00Z",
                view = view(TodoListSection.JustFinished, TodoPhase.Ready),
            ),
            Todo(
                id = "cancelled",
                cancelledAt = "2026-12-21T00:00:00Z",
                view = view(TodoListSection.Done, TodoPhase.Done),
            ),
            Todo(id = "todo", view = view(TodoListSection.Todo)),
        )

        val counts = rows.dualDomainCounts()

        assertEquals(7, counts.open)
        assertEquals(1, counts.needsYou)
        assertEquals(3, counts.inProgress)
        assertEquals(2, counts.sections.needsYou)
        assertEquals(1, counts.sections.canWait)
        assertEquals(2, counts.sections.working)
        assertEquals(1, counts.sections.waiting)
        assertEquals(1, counts.sections.todo)
        assertEquals(1, counts.sections.someday)
        assertEquals(1, counts.sections.justFinished)
        assertEquals(1, counts.sections.done)
    }

    @Test fun dueMergeAddsCountsDeduplicatesIdsAndKeepsEarliestBoundary() {
        val overdue = TodoBoardDueKey.of("overdue")
        val first = TodoBoardDue(
            groups = listOf(TodoBoardDueGroup(overdue, 2, 2, ids("a", "shared"))),
            nextBoundary = "2026-12-23T00:00:00Z",
            zone = "Asia/Tokyo",
        )
        val second = TodoBoardDue(
            groups = listOf(TodoBoardDueGroup(overdue, 1, 1, ids("shared", "b"))),
            nextBoundary = "2026-12-22T00:00:00Z",
            zone = "UTC",
        )

        val merged = requireNotNull(mergeTodoDue(first, second))

        assertEquals(3, merged.groups.single().totalCount)
        assertEquals(3, merged.groups.single().visibleCount)
        assertEquals(ids("a", "shared", "b"), merged.groups.single().todoIds)
        assertEquals("2026-12-22T00:00:00Z", merged.nextBoundary)
        assertEquals("Asia/Tokyo", merged.zone)
    }

    @Test fun personalScheduleOnlyRowsAreSkipped() {
        val item = raw("""{"id":"p1","title":"Schedule","schedule_only":true}""")
        assertNull(personalTodoFromJson(item, null))

        val normal = personalTodoFromJson(raw("""{"id":"p2","title":"Milk"}"""), "work")
        assertEquals("work", normal?.manager)
        assertEquals("personal", normal?.itemType)
        assertTrue(normal?.view?.section == TodoListSection.Todo)
    }

    private fun view(
        section: TodoListSection,
        phase: TodoPhase = when (section) {
            TodoListSection.Done -> TodoPhase.Done
            TodoListSection.JustFinished -> TodoPhase.Ready
            TodoListSection.Someday -> TodoPhase.Someday
            else -> TodoPhase.Todo
        },
    ) = TodoSummary(phase = phase, section = section)

    private fun ids(vararg values: String) = values.map { TodoID(it) }
}
