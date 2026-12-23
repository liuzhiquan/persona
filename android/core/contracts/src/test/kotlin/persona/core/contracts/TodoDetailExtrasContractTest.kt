package persona.core.contracts

import kotlinx.serialization.json.decodeFromJsonElement
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class TodoDetailExtrasContractTest {
    @Test
    fun todoDecodesPersistedImagesAndDefaultsEmptyOnOlderHubs() {
        val withImages = JsonCodec.decodeFromString(
            Todo.serializer(),
            """
            {
              "id": "t1",
              "title": "Screenshot bug",
              "images": [
                {
                  "id": "img-1",
                  "mime": "image/png",
                  "width": 640,
                  "height": 480,
                  "url": "/api/v1/todos/t1/images/img-1",
                  "name": "shot.png",
                  "size": 4096
                }
              ]
            }
            """.trimIndent(),
        )
        assertEquals(1, withImages.images.size)
        val img = withImages.images.single()
        assertEquals("img-1", img.id)
        assertEquals("image/png", img.mime)
        assertEquals(640, img.width)
        assertEquals(480, img.height)
        assertEquals("/api/v1/todos/t1/images/img-1", img.url)
        assertEquals("shot.png", img.name)
        assertEquals(4096, img.size)

        val legacy = JsonCodec.decodeFromString(Todo.serializer(), """{"id":"t2","title":"Legacy"}""")
        assertTrue(legacy.images.isEmpty())
    }

    @Test
    fun storedTodoImagePathAcceptsTaskAndLegacyRoutesWithManagerQueryAndValidatesEverySegment() {
        val imageId = "d0000000-0000-4000-8000-000000000001"
        val legacy = TodoImage(
            id = imageId,
            mime = "image/png",
            width = 10,
            height = 10,
            url = "/api/v1/todos/t1/images/$imageId",
        )
        val legacyPath = "/api/v1/todos/t1/images/$imageId"
        val taskPath = "/api/v1/tasks/t1/images/$imageId"
        assertEquals(legacyPath, storedTodoImagePath("t1", legacy))
        assertEquals(
            taskPath,
            storedTodoImagePath("t1", legacy.copy(url = "$taskPath?manager=work")),
        )
        // The path before '?' is validated; the manager query does not change the owning image route.
        assertEquals(legacyPath, storedTodoImagePath("t1", legacy.copy(url = "  $legacyPath?manager=other  ")))
        // A blank URL defaults to the Core route, matching CoreTaskDetailFormatting.validTaskImagePath.
        assertEquals(taskPath, storedTodoImagePath("t1", legacy.copy(url = "")))
        assertEquals(taskPath, storedTodoImagePath("t1", legacy.copy(url = "   ")))

        // Wrong todo id, external URL, extra path segments, or path traversal must be rejected.
        assertNull(storedTodoImagePath("t2", legacy))
        assertNull(storedTodoImagePath("t1", legacy.copy(url = "https://evil.example$legacyPath")))
        assertNull(storedTodoImagePath("t1", legacy.copy(url = "$legacyPath/../other")))
        assertNull(storedTodoImagePath("t1", legacy.copy(url = "/api/v1/todos/t1/images/../other")))
        assertNull(storedTodoImagePath("t1", legacy.copy(url = "$legacyPath/extra")))
        assertNull(storedTodoImagePath("", legacy))
        assertNull(storedTodoImagePath("t1", legacy.copy(id = "")))

        // IDs are encoded as single path segments instead of accepting their raw separators.
        val encoded = legacy.copy(id = "img/1")
        assertEquals(
            "/api/v1/tasks/t%201/images/img%2F1",
            storedTodoImagePath("t 1", encoded.copy(url = "/api/v1/tasks/t%201/images/img%2F1")),
        )
        assertNull(storedTodoImagePath("t 1", encoded.copy(url = "/api/v1/tasks/t 1/images/img/1")))
    }

    @Test
    fun safeCausalTraceUrlRejectsUserinfoBackslashAndNonHttpSchemes() {
        assertEquals(
            "https://github.com/nwverse/persona/pull/21752",
            safeCausalTraceUrl("https://github.com/nwverse/persona/pull/21752"),
        )
        assertEquals(
            "http://example.com/status",
            safeCausalTraceUrl("  http://example.com/status  "),
        )
        assertNull(safeCausalTraceUrl("https://user:pass@evil.example/pull/1"))
        assertNull(safeCausalTraceUrl("https://evil.example\\@example.com/pull/2"))
        assertNull(safeCausalTraceUrl("javascript:alert(1)"))
        assertNull(safeCausalTraceUrl("file:///etc/passwd"))
        assertNull(safeCausalTraceUrl(""))
        assertNull(safeCausalTraceUrl(null))
    }

    @Test
    fun causalTraceResponseDecodesEventsAndCount() {
        val decoded = JsonCodec.decodeFromString(
            TodoCausalTraceResponse.serializer(),
            """
            {
              "todo_id": "td-1",
              "title": "Ship B2",
              "count": 2,
              "events": [
                {"id":"lifecycle:created","at":"2026-12-03T10:00:00Z","category":"lifecycle","kind":"created","summary":"To-do created"},
                {"id":"pr:opened","at":"2026-12-03T11:00:00Z","category":"pr","kind":"pr_observed","summary":"PR opened","ref":"#99","url":"https://github.com/org/repo/pull/99"}
              ]
            }
            """.trimIndent(),
        )
        assertEquals("td-1", decoded.todoId)
        assertEquals(2, decoded.count)
        assertEquals(2, decoded.events.size)
        assertEquals("pr", decoded.events[1].category)
        assertEquals("#99", decoded.events[1].ref)
        assertEquals("https://github.com/org/repo/pull/99", decoded.events[1].url)
    }
}
