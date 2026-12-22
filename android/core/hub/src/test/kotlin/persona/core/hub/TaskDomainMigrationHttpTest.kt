package persona.core.hub

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import okhttp3.mockwebserver.Dispatcher
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.RecordedRequest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import persona.core.contracts.TodoDue
import persona.core.contracts.api.AssistantManagerChoice
import okhttp3.mockwebserver.MockWebServer
import java.time.LocalDate
import java.util.Collections

class TaskDomainMigrationHttpTest {
    private data class Seen(val method: String, val path: String, val body: JsonObject?, val manager: String?)

    @Before fun resetManagers() {
        AssistantManagerChoice.reset()
        AssistantManagerChoice.forgetItems()
    }

    @After fun clearManagers() = resetManagers()

    private fun apiFor(server: MockWebServer): HttpTasksApi {
        val http = OkHttpClient.Builder().retryOnConnectionFailure(false).build()
        return HttpTasksApi({ path, method, body, options ->
            val requestBody = body?.toString()?.toRequestBody("application/json".toMediaType())
            val request = Request.Builder().url(server.url(path)).method(method, requestBody).apply {
                options.headers.forEach { (key, value) -> header(key, value) }
            }.build()
            http.newCall(request).execute()
        }, MutableStateFlow(emptySet()))
    }

    private fun RecordingServer(respond: (RecordedRequest) -> MockResponse): Pair<MockWebServer, MutableList<Seen>> {
        val seen = Collections.synchronizedList(mutableListOf<Seen>())
        val server = MockWebServer()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val text = request.body.readUtf8()
                seen += Seen(
                    method = request.method.orEmpty(),
                    path = request.path.orEmpty(),
                    body = text.takeIf(String::isNotBlank)?.let {
                        persona.core.contracts.JsonCodec.parseToJsonElement(it).jsonObject
                    },
                    manager = request.getHeader("X-Persona-Manager"),
                )
                return respond(request)
            }
        }
        return server to seen
    }

    private fun json(body: String, status: Int = 200, ownerRows: Boolean = false, vararg headers: Pair<String, String>) =
        MockResponse().setResponseCode(status).setBody(body).apply {
            if (ownerRows) setHeader(TASKS_OWNER_ROWS_HEADER, "1")
            headers.forEach { (key, value) -> setHeader(key, value) }
        }

    private fun error(status: Int, code: String, message: String) =
        json("""{"error":${quote(message)},"code":${quote(code)}}""", status)

    private fun quote(value: String) = kotlinx.serialization.json.JsonPrimitive(value).toString()

    private fun path(request: RecordedRequest) = request.path?.substringBefore('?').orEmpty()

    @Test fun coreListFollowsEveryCursorAndRepeatsOwnerRows() = runBlocking {
        val (server, seen) = RecordingServer { request ->
            when {
                path(request) == "/api/v1/tasks" && request.path?.contains("cursor=c2") == true ->
                    json("""{"tasks":[{"id":"t2","title":"Two","phase":"done"}]}""", ownerRows = true)
                path(request) == "/api/v1/tasks" && request.path?.contains("filter=closed") == true &&
                    request.path?.contains("cursor=older") == true ->
                    json("""{"tasks":[{"id":"t4","title":"Older","phase":"done"}]}""", ownerRows = true)
                path(request) == "/api/v1/tasks" && request.path?.contains("filter=closed") == true ->
                    json(
                        """{"tasks":[{"id":"t3","title":"Three","phase":"done"}],"next_cursor":"older"}""",
                        ownerRows = true,
                    )
                path(request) == "/api/v1/tasks" ->
                    json(
                        """{"tasks":[{"id":"t1","title":"One","phase":"working"}],"next_cursor":"c2"}""",
                        ownerRows = true,
                    )
                path(request) == "/api/v1/modules/personal-todos/items" -> json("""{"items":[]}""")
                else -> error(404, "unexpected_route", request.path.orEmpty())
            }
        }
        server.use {
            val api = apiFor(it)
            val snapshot = api.todoList()
            assertEquals(listOf("t1", "t2", "t3"), snapshot.todos.map { row -> row.id })
            assertEquals("older", snapshot.closedCursors.single().cursor)
            val taskReads = seen.filter { it.path.startsWith("/api/v1/tasks?") && it.path.contains("filter=active") }
            assertEquals(2, taskReads.size)
            assertTrue(taskReads.all { it.path.contains("include=owner_rows") })
            assertFalse(taskReads.first().path.contains("cursor="))
            assertTrue(taskReads[1].path.contains("cursor=c2"))

            val history = api.todoHistory(
                persona.core.contracts.api.TodoHistoryCursor(null, "older"),
            )
            assertEquals(listOf("t4"), history.todos.map { row -> row.id })
            val historyRead = seen.last { it.path.contains("cursor=older") }
            assertTrue(historyRead.path.contains("filter=closed"))
            assertTrue(historyRead.path.contains("include=owner_rows"))
        }
    }

    @Test fun repeatedCursorIsRejectedInsteadOfLooping() = runBlocking {
        val (server, seen) = RecordingServer { request ->
            when (path(request)) {
                "/api/v1/tasks" -> json(
                    """{"tasks":[{"id":"t1","title":"One"}],"next_cursor":"same"}""",
                    ownerRows = true,
                )
                else -> json("""{"items":[]}""")
            }
        }
        server.use {
            val failure = runCatching { apiFor(it).todoList() }.exceptionOrNull()
            assertNotNull(failure)
            assertEquals(2, seen.count { it.path.startsWith("/api/v1/tasks?") })
        }
    }

    @Test fun missingOwnerRowMarkerDiscardsPartialPageAndUsesCompleteLegacyList() = runBlocking {
        val (server, seen) = RecordingServer { request ->
            when (path(request)) {
                "/api/v1/tasks" -> json("""{"tasks":[{"id":"partial","title":"Partial"}]}""")
                "/api/v1/todos" -> json(
                    """{"todos":[{"id":"legacy","title":"Complete"}]}""",
                )
                else -> error(404, "unexpected_route", request.path.orEmpty())
            }
        }
        server.use {
            val snapshot = apiFor(it).todoList()
            assertEquals(listOf("legacy"), snapshot.todos.map { row -> row.id })
            assertEquals(1, seen.count { it.path.startsWith("/api/v1/tasks?") })
            assertEquals(1, seen.count { it.path.startsWith("/api/v1/todos?") })
            assertTrue(seen.none { it.path.contains("personal-todos") })
        }
    }

    @Test fun businessWriteFailuresNeverReplayLegacyTwin() = runBlocking {
        val failures = listOf(
            403 to """{"error":"forbidden","code":"forbidden"}""",
            404 to """{"error":"task is gone","code":"task_not_found"}""",
            404 to """{"error":"this to-do is not available"}""",
            405 to """{"error":"PATCH is not accepted for this item","code":"method_not_allowed"}""",
            409 to """{"error":"conflict","code":"conflict"}""",
            500 to """{"error":"internal","code":"internal"}""",
        )
        for ((index, pair) in failures.withIndex()) {
            val (status, raw) = pair
            val id = "t$index"
            val (server, seen) = RecordingServer { request ->
                when {
                    request.method == "GET" && path(request) == "/api/v1/tasks/$id" ->
                        json("""{"task":{"id":${quote(id)},"title":"Known"}}""")
                    request.method == "PATCH" && path(request) == "/api/v1/tasks/$id" -> json(raw, status)
                    else -> error(404, "unexpected_route", request.path.orEmpty())
                }
            }
            server.use {
                val failure = runCatching { apiFor(it).patchTodo(id, title = "new") }.exceptionOrNull()
                assertNotNull("status $status should fail", failure)
                assertEquals(
                    "status $status must not replay a write",
                    0,
                    seen.count { it.method == "PATCH" && it.path.startsWith("/api/v1/todos/") },
                )
            }
        }
    }

    @Test fun routerAbsenceRetriesAWriteExactlyOnceOnLegacyRoute() = runBlocking {
        val (server, seen) = RecordingServer { request ->
            when {
                request.method == "GET" && path(request) == "/api/v1/tasks/t1" ->
                    json("""{"task":{"id":"t1","title":"Known"}}""")
                request.method == "PATCH" && path(request) == "/api/v1/tasks/t1" ->
                    error(404, "not_found", "Not Found")
                request.method == "PATCH" && path(request) == "/api/v1/todos/t1" ->
                    json("""{"todo":{"id":"t1","title":"new"}}""")
                else -> error(404, "unexpected_route", request.path.orEmpty())
            }
        }
        server.use {
            val made = apiFor(it).patchTodo("t1", title = "new")
            assertEquals("new", made.title)
            assertEquals(1, seen.count { it.method == "PATCH" && it.path.startsWith("/api/v1/tasks/t1") })
            assertEquals(1, seen.count { it.method == "PATCH" && it.path.startsWith("/api/v1/todos/t1") })
        }
    }

    @Test fun personalIdIsResolvedAndPatchedOnlyInPersonalModule() = runBlocking {
        val (server, seen) = RecordingServer { request ->
            when {
                request.method == "GET" && path(request) == "/api/v1/tasks/p1" ->
                    error(404, "task_not_found", "not a task")
                request.method == "GET" && path(request) == "/api/v1/modules/personal-todos/items/p1" ->
                    json("""{"item":{"id":"p1","title":"Milk"}}""")
                request.method == "PATCH" && path(request) == "/api/v1/modules/personal-todos/items/p1" ->
                    json("""{"item":{"id":"p1","title":"Milk","due_date":"2026-12-24"}}""")
                else -> error(404, "unexpected_route", request.path.orEmpty())
            }
        }
        server.use {
            val made = apiFor(it).setTodoDue(
                "p1",
                TodoDue.Day(LocalDate.parse("2026-12-24")),
            )
            assertEquals("2026-12-24", made.dueDate)
            val write = seen.single { it.method == "PATCH" }
            assertEquals("/api/v1/modules/personal-todos/items/p1", write.path)
            assertEquals("2026-12-24", write.body?.get("due_date")?.toString()?.trim('"'))
            assertTrue(seen.none { it.method == "PATCH" && it.path.startsWith("/api/v1/tasks/") })
            assertTrue(seen.none { it.path.startsWith("/api/v1/todos/") })
        }
    }

    @Test fun personalFailureAndModuleAbsenceDoNotEraseCachedRows() = runBlocking {
        var personalReads = 0
        val (server, seen) = RecordingServer { request ->
            when (path(request)) {
                "/api/v1/tasks" -> if (request.path?.contains("filter=closed") == true) {
                    json("""{"tasks":[]}""", ownerRows = true)
                } else {
                    json(
                        """{"tasks":[{"id":"t1","title":"Task","phase":"working"}]}""",
                        ownerRows = true,
                    )
                }
                "/api/v1/modules/personal-todos/items" -> when (++personalReads) {
                    1 -> json("""{"items":[{"id":"p1","title":"Milk"}]}""")
                    2 -> error(500, "internal", "temporary")
                    else -> error(404, "not_found", "Not Found")
                }
                else -> error(404, "unexpected_route", request.path.orEmpty())
            }
        }
        server.use {
            val api = apiFor(it)
            assertEquals(
                listOf("t1", "p1"),
                api.todoList().todos.map { row -> row.id },
            )

            assertNotNull(runCatching { api.todoList() }.exceptionOrNull())

            val afterAbsence = api.todoList()
            assertEquals(
                listOf("t1", "p1"),
                afterAbsence.todos.map { row -> row.id },
            )
            assertEquals(3, personalReads)
        }
    }
}
