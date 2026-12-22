package persona.core.hub

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.mockwebserver.MockResponse
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import persona.core.contracts.JsonCodec
import persona.core.contracts.TodoDecisionBatchItem
import persona.core.contracts.generated.TodoDecisionCauseKind
import persona.core.hub.ProtocolCompatibilityMockServer as MockWebServer

class HttpTasksApiTodoBulkAndDecisionBatchTest {
    private fun taskDetail(id: String) = MockResponse().setBody(
        """{"task":{"id":"$id","title":"Task $id","item_type":"task"}}""",
    )

    private fun apiFor(server: MockWebServer): HttpTasksApi {
        val http = OkHttpClient.Builder().retryOnConnectionFailure(false).build()
        return HttpTasksApi({ path, method, body, options ->
            val rb = body?.toString()?.toRequestBody("application/json".toMediaType())
            val req = Request.Builder().url(server.url(path)).method(method, rb).apply {
                options.headers.forEach { (k, v) -> header(k, v) }
            }.build()
            http.newCall(req).execute()
        }, MutableStateFlow(emptySet()))
    }

    @Test
    fun clearTodoDueSendsDueAtNullAndDecodesUpdatedTodo() = runBlocking {
        MockWebServer().use { server ->
            val api = apiFor(server)
            server.enqueue(taskDetail("t1"))
            server.enqueue(
                MockResponse().setBody("""{"task":{"id":"t1","title":"Ship build","due_at":null,"due_date":null}}"""),
            )
            val updated = api.clearTodoDue("t1")
            assertEquals("t1", updated.id)
            assertNull(updated.dueAt)
            assertNull(updated.dueDate)

            val resolve = server.takeRequest()
            assertEquals("GET", resolve.method)
            assertEquals("/api/v1/tasks/t1", resolve.path)
            val recorded = server.takeRequest()
            assertEquals("PATCH", recorded.method)
            assertEquals("/api/v1/tasks/t1", recorded.path)
            val body = JsonCodec.parseToJsonElement(recorded.body.readUtf8()).jsonObject
            assertEquals(JsonNull, body["due_at"])
        }
    }

    @Test
    fun setTodoPrioritySendsPriorityPatch() = runBlocking {
        MockWebServer().use { server ->
            val api = apiFor(server)
            server.enqueue(taskDetail("t2"))
            server.enqueue(
                MockResponse().setBody("""{"task":{"id":"t2","title":"Triage CI","priority":"high"}}"""),
            )
            val updated = api.setTodoPriority("t2", "high")
            assertEquals("high", updated.priority)

            assertEquals("GET", server.takeRequest().method)
            val recorded = server.takeRequest()
            assertEquals("PATCH", recorded.method)
            assertEquals("/api/v1/tasks/t2", recorded.path)
            val body = JsonCodec.parseToJsonElement(recorded.body.readUtf8()).jsonObject
            assertEquals("high", body["priority"]?.jsonPrimitive?.content)
        }
    }

    @Test
    fun submitTodoDecisionsBatchPostsRoundBoundPayloadAndDecodesPartialResults() = runBlocking {
        // One manager group is expected for t1 and t2, independent of stamps left by other test classes.
        persona.core.contracts.api.AssistantManagerChoice.reset()
        persona.core.contracts.api.AssistantManagerChoice.forgetItems()
        MockWebServer().use { server ->
            val api = apiFor(server)
            // Both unknown ids are resolved read-only; neither is written through the Personal or legacy route.
            server.enqueue(taskDetail("t1"))
            server.enqueue(taskDetail("t2"))
            server.enqueue(
                MockResponse().setBody(
                    """
                    {
                      "results": [
                        {"task_id": "t1", "ok": true},
                        {"task_id": "t2", "ok": false, "status": 409,
                         "error": {"status": 409, "code": "decision_round_stale", "message": "decision round is stale"}}
                      ],
                      "succeeded": 1,
                      "failed": 1
                    }
                    """.trimIndent(),
                ),
            )
            val response = api.submitTodoDecisionsBatch(
                listOf(
                    TodoDecisionBatchItem(
                        todoId = "t1",
                        option = "Merge now",
                        expectedAskId = "todo:decision@2026-12-03T08:00:00Z",
                        expectedAskedAt = "2026-12-03T08:00:00Z",
                    ),
                    TodoDecisionBatchItem(
                        todoId = "t2",
                        reply = "Wait for CI",
                        expectedAskId = "todo:decision@2026-12-03T08:05:00Z",
                        expectedAskedAt = "2026-12-03T08:05:00Z",
                    ),
                ),
            )
            assertEquals(1, response.succeeded)
            assertEquals(1, response.failed)
            assertEquals(2, response.results.size)
            assertTrue(response.results[0].ok)
            assertFalse(response.results[1].ok)
            assertEquals(409, response.results[1].status)
            assertEquals("decision round is stale", response.results[1].error)

            val resolveFirst = server.takeRequest()
            assertEquals("GET", resolveFirst.method)
            assertEquals("/api/v1/tasks/t1", resolveFirst.path)
            val resolveSecond = server.takeRequest()
            assertEquals("GET", resolveSecond.method)
            assertEquals("/api/v1/tasks/t2", resolveSecond.path)
            val recorded = server.takeRequest()
            assertEquals("POST", recorded.method)
            assertEquals("/api/v1/modules/task-workspace/decisions/batch", recorded.path)
            val payload = JsonCodec.parseToJsonElement(recorded.body.readUtf8()).jsonObject
            val items = payload["items"]!!.jsonArray
            assertEquals(2, items.size)
            val first = items[0] as JsonObject
            assertEquals("t1", first["task_id"]?.jsonPrimitive?.content)
            assertNull(first["todo_id"])
            assertEquals("Merge now", first["option"]?.jsonPrimitive?.content)
            assertNull(first["reply"])
            assertEquals("todo:decision@2026-12-03T08:00:00Z", first["expected_ask_id"]?.jsonPrimitive?.content)
            assertEquals("2026-12-03T08:00:00Z", first["expected_asked_at"]?.jsonPrimitive?.content)
            val second = items[1] as JsonObject
            assertEquals("Wait for CI", second["reply"]?.jsonPrimitive?.content)
            assertNull(second["option"])
        }
    }

    @Test
    fun todoDecisionGroupsDecodesClustersAndFallsBackToNullOn404Or409() = runBlocking {
        MockWebServer().use { server ->
            val api = apiFor(server)
            server.enqueue(
                MockResponse().setBody(
                    """
                    {
                      "groups": [
                        {
                          "key": "pr:https://github.com/org/repo/pull/42",
                          "cause_kind": "shared_pr",
                          "label": "PR #42",
                          "url": "https://github.com/org/repo/pull/42",
                          "items": [{"task_id": "t1"}, {"task_id": "t2"}],
                          "count": 2
                        }
                      ],
                      "total_pending": 2
                    }
                    """.trimIndent(),
                ),
            )
            val groups = api.todoDecisionGroups()
            assertEquals(2, groups?.totalPending)
            assertEquals(1, groups?.groups?.size)
            assertEquals(TodoDecisionCauseKind.SharedPr, groups?.groups?.first()?.causeKind)
            assertEquals(listOf("t1", "t2"), groups?.groups?.first()?.todoIds?.map { it.raw })
            assertEquals("/api/v1/modules/task-workspace/decisions/groups", server.takeRequest().path)

            server.enqueue(MockResponse().setResponseCode(409).setBody("""{"code":"todos_v2_disabled","error":"disabled"}"""))
            assertNull(api.todoDecisionGroups())
            assertEquals("/api/v1/modules/task-workspace/decisions/groups", server.takeRequest().path)

            // A provable router miss on the workspace route permits the one legacy GET twin; its 404 then maps to null.
            server.enqueue(MockResponse().setResponseCode(404).setBody("""{"error":"not found"}"""))
            server.enqueue(MockResponse().setResponseCode(404).setBody("""{"error":"not found"}"""))
            assertNull(api.todoDecisionGroups())
            assertEquals("/api/v1/modules/task-workspace/decisions/groups", server.takeRequest().path)
            assertEquals("/api/v1/todos/decisions/groups", server.takeRequest().path)
            assertEquals(4, server.requestCount)
        }
    }
}
