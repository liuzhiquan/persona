package persona.core.hub

import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.mockwebserver.MockResponse
import okio.Buffer
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import persona.core.contracts.JsonCodec
import persona.core.contracts.TodoImageUpload
import persona.core.contracts.TodoImagesNotSavedException
import persona.core.contracts.api.RequestManager
import persona.core.hub.ProtocolCompatibilityMockServer as MockWebServer

class HttpTasksApiTodoDetailExtrasTest {
    private fun apiFor(server: MockWebServer): HttpTasksApi {
        val http = OkHttpClient.Builder().retryOnConnectionFailure(false).build()
        return HttpTasksApi({ path, method, body, options ->
            val rb = body?.toString()?.toRequestBody("application/json".toMediaType())
            val req = Request.Builder().url(server.url(path)).method(method, rb).apply {
                options.headers.forEach { (k, v) -> header(k, v) }
            }.build()
            http.newCall(req).execute()
        }, MutableStateFlow(setOf("todo_images")))
    }

    @Test
    fun createTodoWithImagesSendsOpIdAndVerifiesPersistedMetadata() = runBlocking {
        MockWebServer().use { server ->
            val api = apiFor(server)
            // The N-1 hub lacks the Core create route, so the one proven router miss falls back to /todos.
            server.enqueue(MockResponse().setResponseCode(404).setBody("Not Found"))
            server.enqueue(
                MockResponse().setBody(
                    """
                    {
                      "todo": {
                        "id": "t-img-1",
                        "title": "Check UI",
                        "images": [
                          {"id":"img-1","mime":"image/png","width":2,"height":2,"url":"/api/v1/todos/t-img-1/images/img-1","name":"shot.png","size":8}
                        ]
                      }
                    }
                    """.trimIndent(),
                ),
            )
            val created = api.createTodoWithImages(
                title = "Check UI",
                notes = "See shot",
                images = listOf(TodoImageUpload(id = "img-1", mime = "image/png", data = "iVBORw==", name = "shot.png")),
                operationId = "op-123",
            )
            assertEquals("t-img-1", created.id)
            assertEquals(1, created.images.size)

            val primary = server.takeRequest()
            assertEquals("POST", primary.method)
            assertEquals("/api/v1/tasks", primary.path)
            assertEquals("op-123", primary.getHeader("X-Persona-Op-Id"))
            val req = server.takeRequest()
            assertEquals("POST", req.method)
            assertEquals("/api/v1/todos", req.path)
            assertEquals("op-123", req.getHeader("X-Persona-Op-Id"))
            val body = JsonCodec.parseToJsonElement(req.body.readUtf8()).jsonObject
            assertEquals(1, body["images"]?.jsonArray?.size)
            assertEquals("img-1", body["images"]?.jsonArray?.get(0)?.jsonObject?.get("id")?.jsonPrimitive?.content)
            // The rich legacy receipt already proves the images were saved: no detail GET and no DELETE.
            assertEquals(2, server.requestCount)
        }
    }

    @Test
    fun createTodoWithImagesRollsBackWhenOlderHubDropsImages() = runBlocking {
        MockWebServer().use { server ->
            val api = apiFor(server)
            // Older hub accepts POST /todos but ignores images field.
            server.enqueue(MockResponse().setResponseCode(404).setBody("Not Found"))
            server.enqueue(MockResponse().setBody("""{"todo":{"id":"t-drop","title":"Dropped"}}"""))
            // The legacy create receipt already establishes the domain, so compensation goes straight to /todos.
            server.enqueue(MockResponse().setBody("""{"ok":true}"""))
            try {
                api.createTodoWithImages(
                    title = "Dropped",
                    images = listOf(TodoImageUpload(id = "img-1", mime = "image/png", data = "iVBORw==", name = "shot.png")),
                    operationId = "op-drop",
                )
                fail("Expected TodoImagesNotSavedException")
            } catch (e: TodoImagesNotSavedException) {
                assertFalse(e.cleanupFailed)
            }
            val postPrimary = server.takeRequest()
            assertEquals("POST", postPrimary.method)
            assertEquals("/api/v1/tasks", postPrimary.path)
            val postReq = server.takeRequest()
            assertEquals("POST", postReq.method)
            assertEquals("/api/v1/todos", postReq.path)
            val delReq = server.takeRequest()
            assertEquals("DELETE", delReq.method)
            assertEquals("/api/v1/todos/t-drop", delReq.path)
            assertEquals(3, server.requestCount)
        }
    }

    @Test
    fun createTodoWithImagesRollbackTwinFallsBackToTodosWithExplicitOwner() = runBlocking {
        MockWebServer().use { server ->
            val api = apiFor(server)
            // Core accepts the create but its narrow TaskWritten receipt omits images.
            server.enqueue(
                MockResponse().setBody(
                    """{"task":{"id":"t-drop-owner","manager":"mgr-rollback","title":"Dropped"}}""",
                ),
            )
            // Image confirmation reads Core detail once; it also lacks the requested images.
            server.enqueue(
                MockResponse().setBody(
                    """{"task":{"id":"t-drop-owner","manager":"mgr-rollback","title":"Dropped","images":[]}}""",
                ),
            )
            // N-1 hub has no /tasks delete twin: provable router 404 -> one /todos retry.
            server.enqueue(MockResponse().setResponseCode(404).setBody("Not Found"))
            server.enqueue(MockResponse().setBody("""{"ok":true}"""))
            try {
                withContext(RequestManager("mgr-rollback")) {
                    api.createTodoWithImages(
                        title = "Dropped",
                        images = listOf(TodoImageUpload(id = "img-1", mime = "image/png", data = "iVBORw==", name = "shot.png")),
                    )
                }
                fail("Expected TodoImagesNotSavedException")
            } catch (e: TodoImagesNotSavedException) {
                assertFalse(e.cleanupFailed)
            }
            server.takeRequest() // POST /tasks
            val detail = server.takeRequest()
            assertEquals("GET", detail.method)
            assertEquals("/api/v1/tasks/t-drop-owner", detail.path)
            assertEquals("mgr-rollback", detail.getHeader(ManagerHeader))
            val primary = server.takeRequest()
            assertEquals("DELETE", primary.method)
            assertEquals("/api/v1/tasks/t-drop-owner", primary.path)
            assertEquals("mgr-rollback", primary.getHeader(ManagerHeader))
            val legacy = server.takeRequest()
            assertEquals("DELETE", legacy.method)
            assertEquals("/api/v1/todos/t-drop-owner", legacy.path)
            assertEquals("mgr-rollback", legacy.getHeader(ManagerHeader))
            assertEquals(4, server.requestCount)
        }
    }

    @Test
    fun createTodoWithImagesReportsCleanupFailureWhenDeleteFails() = runBlocking {
        MockWebServer().use { server ->
            val api = apiFor(server)
            server.enqueue(MockResponse().setBody("""{"task":{"id":"t-drop-2","title":"Dropped"}}"""))
            server.enqueue(MockResponse().setBody("""{"task":{"id":"t-drop-2","title":"Dropped","images":[]}}"""))
            server.enqueue(MockResponse().setResponseCode(500).setBody("""{"error":"boom"}"""))
            try {
                api.createTodoWithImages(
                    title = "Dropped",
                    images = listOf(TodoImageUpload(id = "img-1", mime = "image/png", data = "iVBORw==")),
                    operationId = "op-drop-2",
                )
                fail("Expected TodoImagesNotSavedException")
            } catch (e: TodoImagesNotSavedException) {
                assertTrue(e.cleanupFailed)
            }
            assertEquals("POST", server.takeRequest().method)
            assertEquals("GET", server.takeRequest().method)
            val cleanup = server.takeRequest()
            assertEquals("DELETE", cleanup.method)
            assertEquals("/api/v1/tasks/t-drop-2", cleanup.path)
            // A 500 is a business/server failure and must not be replayed at the legacy prefix.
            assertEquals(3, server.requestCount)
        }
    }

    @Test
    fun createTodoWithImagesDoesNotDeleteWhenDetailConfirmationIsUncertain() = runBlocking {
        MockWebServer().use { server ->
            val api = apiFor(server)
            server.enqueue(MockResponse().setBody("""{"task":{"id":"t-uncertain","title":"Maybe saved"}}"""))
            server.enqueue(MockResponse().setResponseCode(500).setBody("""{"error":"detail unavailable"}"""))
            try {
                api.createTodoWithImages(
                    title = "Maybe saved",
                    images = listOf(TodoImageUpload(id = "img-1", mime = "image/png", data = "iVBORw==")),
                    operationId = "op-uncertain",
                )
                fail("Expected the uncertain detail read to abort compensation")
            } catch (e: java.io.IOException) {
                assertTrue(e.message.orEmpty().contains("confirm uploaded images"))
            }
            assertEquals("POST", server.takeRequest().method)
            assertEquals("GET", server.takeRequest().method)
            // No compensating DELETE: the create may actually have persisted the images.
            assertEquals(2, server.requestCount)
        }
    }

    @Test
    fun todoImageBytesReadsBinaryPayloadWithManagerHeader() = runBlocking {
        MockWebServer().use { server ->
            val api = apiFor(server)
            val png = byteArrayOf(0x89.toByte(), 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A)
            server.enqueue(
                MockResponse()
                    .addHeader("Content-Type", "image/png")
                    .setBody(Buffer().write(png)),
            )
            val bytes = api.todoImageBytes("t1", "img-1", manager = "mgr-team")
            assertArrayEquals(png, bytes)
            val req = server.takeRequest()
            assertEquals("GET", req.method)
            assertEquals("/api/v1/tasks/t1/images/img-1", req.path)
            assertEquals("mgr-team", req.getHeader(ManagerHeader))
        }
    }

    @Test
    fun todoImageBytesFallsBackToTodosOnceOnRouterMissAndKeepsManagerHeader() = runBlocking {
        MockWebServer().use { server ->
            val api = apiFor(server)
            val png = byteArrayOf(0x89.toByte(), 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A)
            // N-1 hub has no /tasks image route: a codeless plain router 404 before any handler.
            server.enqueue(MockResponse().setResponseCode(404).setBody("Not Found"))
            server.enqueue(
                MockResponse()
                    .addHeader("Content-Type", "image/png")
                    .setBody(Buffer().write(png)),
            )
            val bytes = api.todoImageBytes("t1", "img-1", manager = "mgr-team")
            assertArrayEquals(png, bytes)

            val primary = server.takeRequest()
            assertEquals("/api/v1/tasks/t1/images/img-1", primary.path)
            assertEquals("mgr-team", primary.getHeader(ManagerHeader))
            val legacy = server.takeRequest()
            assertEquals("/api/v1/todos/t1/images/img-1", legacy.path)
            assertEquals("mgr-team", legacy.getHeader(ManagerHeader))
            assertEquals(2, server.requestCount)
        }
    }

    @Test
    fun todoImageBytesHandlerMissingImageIsNeverReplayed() = runBlocking {
        MockWebServer().use { server ->
            val api = apiFor(server)
            server.enqueue(
                MockResponse().setResponseCode(404)
                    .setBody("""{"code":"todo_image_not_found","error":"image not found"}"""),
            )
            try {
                api.todoImageBytes("t1", "missing")
                fail("Expected HubFailure for a handler-level missing image")
            } catch (e: HubFailure) {
                assertEquals(404, e.status)
                assertEquals("todo_image_not_found", e.code)
            }
            val req = server.takeRequest()
            assertEquals("/api/v1/tasks/t1/images/missing", req.path)
            assertEquals(1, server.requestCount)
        }
    }
}
