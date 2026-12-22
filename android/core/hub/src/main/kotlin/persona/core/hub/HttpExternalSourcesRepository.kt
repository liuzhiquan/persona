package persona.core.hub

import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.withContext
import kotlinx.serialization.SerializationException
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.put
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import persona.core.contracts.GroupKeys
import persona.core.contracts.JsonCodec
import persona.core.contracts.api.AssistantManagerChoice
import persona.core.contracts.api.DirectionDetailRead
import persona.core.contracts.api.DirectionFilingResult
import persona.core.contracts.api.DirectionNotesConflictException
import persona.core.contracts.api.DirectionNotesResult
import persona.core.contracts.api.EXTERNAL_POLICY_BATCH_MAX
import persona.core.contracts.api.ExternalBinding
import persona.core.contracts.api.ExternalBindingInput
import persona.core.contracts.api.ExternalBindingLookup
import persona.core.contracts.api.ExternalBindingSummary
import persona.core.contracts.api.ExternalDirectionInfo
import persona.core.contracts.api.ExternalEffectivePolicy
import persona.core.contracts.api.ExternalPolicy
import persona.core.contracts.api.ExternalPolicyBatchReadResponse
import persona.core.contracts.api.ExternalRef
import persona.core.contracts.api.ExternalScopedPolicy
import persona.core.contracts.api.ExternalSourcesApi
import persona.core.contracts.api.ExternalSummaryRange
import persona.core.contracts.api.ExternalSummaryWindow
import persona.core.contracts.api.ExternalTodoInfo
import persona.core.contracts.api.ExternalTodoView
import persona.core.contracts.api.ManagerRoster
import persona.core.contracts.api.PersonalTodosModule
import persona.core.contracts.api.RequestManager
import persona.core.contracts.api.isExternalBatchPolicyUnsupported

/** Narrow Core task-list page: the pickers consume identity, lifecycle and direction only. */
private data class ExternalCoreTaskPage(
    val tasks: List<ExternalCoreTodo> = emptyList(),
    val nextCursor: String? = null,
)

private data class ExternalCoreTodo(
    val id: String,
    val manager: String? = null,
    val title: String = "",
    val phase: String? = null,
    val doneAt: String? = null,
    val cancelledAt: String? = null,
    val directionId: String? = null,
    val effectiveDirectionId: String? = null,
)

/** Personal To-do list row; the user-defined `section` is a label, not the Core list section. */
private data class ExternalPersonalTodo(
    val id: String,
    val title: String = "",
    val doneAt: String? = null,
    val somedayUntil: String? = null,
    val scheduleOnly: Boolean = false,
)

/**
 * Hub HTTP client for external source bindings, channel default policies, effective policy previews,
 * and direction/to-do destination lookups.
 *
 * Carries `X-Persona-Manager` / `?manager=` scoping and enforces `checkScope()` before and after
 * every HTTP round trip and JSON decode.
 */
class HttpExternalSourcesRepository private constructor(
    private val execute: suspend (path: String, method: String, body: RequestBody?, headers: Map<String, String>) -> Response,
    private val isCurrent: () -> Boolean,
    private val pinnedManager: String?,
    private val dispatcher: CoroutineDispatcher,
    private val batchUnsupportedManagers: MutableSet<String>,
) : ExternalSourcesApi {

    constructor(
        connection: OkHttpHubConnection,
        isCurrent: () -> Boolean = { true },
        dispatcher: CoroutineDispatcher = Dispatchers.Default,
    ) : this(
        execute = { path, method, body, headers ->
            connection.request(path, method, body, headers)
        },
        isCurrent = isCurrent,
        pinnedManager = null,
        dispatcher = dispatcher,
        batchUnsupportedManagers = ConcurrentHashMap.newKeySet(),
    )

    constructor(
        baseUrl: String,
        token: String,
        client: OkHttpClient,
        isCurrent: () -> Boolean = { true },
        dispatcher: CoroutineDispatcher = Dispatchers.Default,
    ) : this(
        execute = fixedExecutor(baseUrl, token, client),
        isCurrent = isCurrent,
        pinnedManager = null,
        dispatcher = dispatcher,
        batchUnsupportedManagers = ConcurrentHashMap.newKeySet(),
    )

    override fun forManager(manager: String?): ExternalSourcesApi = HttpExternalSourcesRepository(
        execute = execute,
        isCurrent = isCurrent,
        pinnedManager = manager.orEmpty(),
        dispatcher = dispatcher,
        batchUnsupportedManagers = batchUnsupportedManagers,
    )

    private fun checkScope() {
        if (!isCurrent()) throw CancellationException("Pairing changed")
    }

    private suspend fun effectiveManager(): String? =
        pinnedManager ?: currentCoroutineContext()[RequestManager]?.id

    private data class RawReply(val text: String, val ownerRows: Boolean)

    private suspend fun callRaw(
        path: String,
        method: String = "GET",
        body: JsonElement? = null,
        managerOverride: String? = null,
    ): String = callRawReply(path, method, body, managerOverride).text

    private suspend fun callRawReply(
        path: String,
        method: String = "GET",
        body: JsonElement? = null,
        managerOverride: String? = null,
    ): RawReply {
        checkScope()
        val manager = managerOverride ?: effectiveManager()
        val headers = if (!manager.isNullOrBlank()) mapOf(ManagerHeader to manager) else emptyMap()
        val requestBody = body?.toString()?.toRequestBody(JSON_MEDIA_TYPE)
        val runCall: suspend () -> Response = { execute(path, method, requestBody, headers) }
        val response = if (manager != null) {
            withContext(RequestManager(manager)) { runCall() }
        } else {
            runCall()
        }
        return response.use { res ->
            checkScope()
            if (!res.isSuccessful) throw HubFailure.from(res)
            RawReply(
                text = res.body?.string().orEmpty(),
                ownerRows = res.header(TASKS_OWNER_ROWS_HEADER) == "1" ||
                    res.header(TASK_OWNER_ROWS_HEADER_SINGULAR) == "1",
            )
        }
    }

    private suspend fun parseJsonObject(text: String): JsonObject {
        if (text.isBlank()) return JsonObject(emptyMap())
        val parsed = withContext(dispatcher) {
            try {
                JsonCodec.parseToJsonElement(text) as? JsonObject ?: throw HubFailure(HubError.Protocol)
            } catch (error: SerializationException) {
                throw HubFailure(HubError.Protocol, cause = error)
            }
        }
        checkScope()
        return parsed
    }

    private suspend fun callJsonObject(
        path: String,
        method: String = "GET",
        body: JsonElement? = null,
        managerOverride: String? = null,
    ): JsonObject = parseJsonObject(callRaw(path, method, body, managerOverride))

    private suspend inline fun <reified T> decode(text: String): T {
        val decoded = withContext(dispatcher) {
            try {
                JsonCodec.decodeFromString<T>(text)
            } catch (error: SerializationException) {
                throw HubFailure(HubError.Protocol, cause = error)
            }
        }
        checkScope()
        return decoded
    }

    override suspend fun listBindings(
        targetKind: String?,
        targetId: String?,
        provider: String?,
        externalRef: ExternalRef?,
    ): List<ExternalBinding> {
        val path = buildApiPath(
            listOf("assistant", "external-source-bindings"),
            buildMap {
                targetKind?.takeIf { it.isNotBlank() }?.let { put("target_kind", it) }
                targetId?.takeIf { it.isNotBlank() }?.let { put("target_id", it) }
                provider?.takeIf { it.isNotBlank() }?.let { put("provider", it) }
                externalRef?.let { put("external_ref", it.toWireJson().toString()) }
            },
        )
        val obj = callJsonObject(path)
        val list = obj["bindings"] as? JsonArray ?: return emptyList()
        val decoded = withContext(dispatcher) {
            try {
                JsonCodec.decodeFromJsonElement(ListSerializer(ExternalBinding.serializer()), list)
            } catch (error: SerializationException) {
                throw HubFailure(HubError.Protocol, cause = error)
            }
        }
        checkScope()
        return decoded
    }

    override suspend fun saveBinding(input: ExternalBindingInput, id: String?): ExternalBinding {
        val cleanId = id?.trim()?.takeIf { it.isNotEmpty() }
        if (cleanId != null) require(cleanId != "." && cleanId != "..") { "Invalid binding id" }
        val segments = if (cleanId != null) {
            listOf("assistant", "external-source-bindings", cleanId)
        } else {
            listOf("assistant", "external-source-bindings")
        }
        val method = if (cleanId != null) "PUT" else "POST"
        val text = callRaw(buildApiPath(segments), method = method, body = input.toWireJson())
        return decode(text)
    }

    override suspend fun deleteBinding(id: String) {
        val cleanId = id.trim()
        require(cleanId.isNotEmpty() && cleanId != "." && cleanId != "..") { "Invalid binding id" }
        callRaw(buildApiPath(listOf("assistant", "external-source-bindings", cleanId)), method = "DELETE")
    }

    override suspend fun lookupBindings(externalRef: ExternalRef): ExternalBindingLookup {
        val path = buildApiPath(
            listOf("assistant", "external-source-bindings", "lookup"),
            mapOf("external_ref" to externalRef.toWireJson().toString()),
        )
        return decode(callRaw(path))
    }

    override suspend fun bindingSummary(
        provider: String?,
        channel: String?,
        range: ExternalSummaryRange,
        window: ExternalSummaryWindow?,
    ): ExternalBindingSummary {
        val path = buildApiPath(
            listOf("assistant", "external-source-bindings", "summary"),
            buildMap {
                provider?.takeIf { it.isNotBlank() }?.let { put("provider", it) }
                channel?.takeIf { it.isNotBlank() }?.let { put("channel", it) }
                if (range == ExternalSummaryRange.All) put("include_done", "true")
                if (range == ExternalSummaryRange.Finished) put("done_only", "true")
                window?.let {
                    put("limit", it.limit.toString())
                    put("offset", it.offset.coerceAtLeast(0).toString())
                }
            },
        )
        return decode(callRaw(path))
    }

    override suspend fun readPolicy(externalRef: ExternalRef): ExternalScopedPolicy {
        val path = buildApiPath(
            listOf("assistant", "external-source-policies"),
            mapOf("external_ref" to externalRef.toWireJson().toString()),
        )
        return decode(callRaw(path))
    }

    override suspend fun readPoliciesBatch(externalRefs: List<ExternalRef>): ExternalPolicyBatchReadResponse {
        val uniqueRefs = ArrayList<ExternalRef>(externalRefs.size)
        val seen = HashSet<String>(externalRefs.size)
        for (ref in externalRefs) {
            if (seen.add(canonicalBatchKey(ref))) uniqueRefs.add(ref)
        }
        if (uniqueRefs.isEmpty()) return ExternalPolicyBatchReadResponse()

        val managerKey = effectiveManager().orEmpty()
        if (managerKey in batchUnsupportedManagers) {
            return readPoliciesFallback(uniqueRefs)
        }

        val collected = ArrayList<ExternalScopedPolicy>(uniqueRefs.size)
        var offset = 0
        while (offset < uniqueRefs.size) {
            checkScope()
            val end = minOf(offset + EXTERNAL_POLICY_BATCH_MAX, uniqueRefs.size)
            val chunk = uniqueRefs.subList(offset, end)
            val payload = buildJsonObject {
                put("external_refs", buildJsonArray { chunk.forEach { add(it.toWireJson()) } })
            }
            try {
                val obj = callJsonObject(
                    buildApiPath(listOf("assistant", "external-source-policies", "batch")),
                    method = "POST",
                    body = payload,
                )
                val arr = obj["policies"] as? JsonArray ?: return readPoliciesFallback(uniqueRefs)
                val rows = withContext(dispatcher) {
                    try {
                        JsonCodec.decodeFromJsonElement(ListSerializer(ExternalScopedPolicy.serializer()), arr)
                    } catch (error: SerializationException) {
                        throw HubFailure(HubError.Protocol, cause = error)
                    }
                }
                checkScope()
                collected.addAll(rows)
            } catch (error: Throwable) {
                if (error is CancellationException) throw error
                if (isExternalBatchPolicyUnsupported(error)) {
                    batchUnsupportedManagers.add(managerKey)
                    return readPoliciesFallback(uniqueRefs)
                }
                throw error
            }
            offset = end
        }
        return ExternalPolicyBatchReadResponse(collected)
    }

    private suspend fun readPoliciesFallback(refs: List<ExternalRef>): ExternalPolicyBatchReadResponse {
        val policies = ArrayList<ExternalScopedPolicy>(refs.size)
        var firstError: Throwable? = null
        for (ref in refs) {
            checkScope()
            try {
                val row = readPolicy(ref)
                policies.add(row)
            } catch (error: Throwable) {
                if (error is CancellationException) throw error
                if (firstError == null) firstError = error
            }
        }
        if (policies.isEmpty() && firstError != null) throw firstError
        return ExternalPolicyBatchReadResponse(policies)
    }

    override suspend fun savePolicy(externalRef: ExternalRef, policy: ExternalPolicy): ExternalScopedPolicy {
        val path = buildApiPath(
            listOf("assistant", "external-source-policies"),
            mapOf("external_ref" to externalRef.toWireJson().toString()),
        )
        val text = callRaw(path, method = "PUT", body = policy.toWireJson())
        return decode(text)
    }

    override suspend fun effectivePolicy(externalRef: ExternalRef, bindingId: String?): ExternalEffectivePolicy {
        val path = buildApiPath(
            listOf("assistant", "external-source-policies", "effective"),
            buildMap {
                put("external_ref", externalRef.toWireJson().toString())
                bindingId?.trim()?.takeIf { it.isNotEmpty() }?.let { put("binding_id", it) }
            },
        )
        return decode(callRaw(path))
    }

    override suspend fun directions(): List<ExternalDirectionInfo> {
        val obj = callJsonObject(buildApiPath(listOf("assistant", "leaders")))
        val list = obj["leaders"] as? JsonArray ?: return emptyList()
        val decoded = withContext(dispatcher) {
            try {
                JsonCodec.decodeFromJsonElement(ListSerializer(ExternalDirectionInfo.serializer()), list)
            } catch (error: SerializationException) {
                throw HubFailure(HubError.Protocol, cause = error)
            }
        }
        checkScope()
        return decoded
    }

    override suspend fun todos(): List<ExternalTodoInfo> {
        // A non-null blank manager is an explicit pin to the default assistant; only a null manager is unscoped.
        val scopedManager = effectiveManager()
        val manager = scopedManager?.takeIf { it.isNotBlank() }
        val personalManager = manager ?: scopedManager?.let { ManagerRoster.ASSISTANT_MANAGER }
        val core = try {
            readCoreTodos(manager)
        } catch (failure: HubFailure) {
            // Only a provable pre-handler router miss may cross prefixes. Business 404/403/409/5xx and timeouts
            // propagate instead of issuing a second read under the legacy name.
            if (failure.allowsLegacyTodosFallback()) null else throw failure
        }
        val rows = if (core == null) {
            // The legacy ledger already contains Personal rows, so this is the single complete fallback read.
            readLegacyTodos(manager)
        } else {
            val coreIds = core.mapTo(HashSet()) { it.id }
            core + personalTargets(personalManager).flatMap { target ->
                readPersonalTodos(target, coreIds)
            }
        }
        if (scopedManager == null) return rows
        val targetManager = scopedManager.ifBlank { ManagerRoster.ASSISTANT_MANAGER }
        return rows.filter { row ->
            val owner = row.manager?.trim()?.takeIf { it.isNotEmpty() } ?: ManagerRoster.ASSISTANT_MANAGER
            owner == targetManager
        }
    }

    /** An unscoped list covers every installed manager; a pinned source reads only that manager's Personal items. */
    private fun personalTargets(manager: String?): List<String?> {
        if (manager != null) return listOf(manager)
        val roster = AssistantManagerChoice.roster() ?: return listOf(null)
        val installed = roster.installed
        if (installed.isEmpty()) return listOf(null)
        return installed.filter { entry ->
            entry.moduleFeatures?.let { PersonalTodosModule.FEATURE in it } ?: true
        }.map { it.id }
    }

    /**
     * Pages the Core task ledger with the owner-rows opt-in. Returns null when any page lacks the honoring marker:
     * an older manager ignored `include=owner_rows`, so the caller discards the partial set and reads `/todos` once.
     */
    private suspend fun readCoreTodos(defaultManager: String?): List<ExternalTodoInfo>? {
        val rows = ArrayList<ExternalCoreTodo>()
        val visitedCursors = HashSet<String>()
        var cursor: String? = null
        while (true) {
            val query = buildMap {
                put("include", TASK_OWNER_ROWS_INCLUDE)
                put("limit", TASK_PAGE_LIMIT)
                cursor?.takeIf { it.isNotBlank() }?.let { put("cursor", it) }
            }
            val reply = callRawReply(buildApiPath(listOf("tasks"), query))
            if (!reply.ownerRows) return null
            val page = parseCoreTaskPage(parseJsonObject(reply.text))
            rows.addAll(page.tasks)
            val next = page.nextCursor?.takeIf { it.isNotBlank() } ?: break
            if (!visitedCursors.add(next)) {
                throw HubFailure(HubError.Protocol, message = "Repeated task page cursor")
            }
            cursor = next
        }
        return rows.map { it.toExternalTodoInfo(defaultManager) }
    }

    private suspend fun readLegacyTodos(defaultManager: String?): List<ExternalTodoInfo> {
        val obj = callJsonObject(buildApiPath(listOf("todos")))
        val list = obj["todos"] as? JsonArray ?: return emptyList()
        return decodeExternalTodos(list).map { row ->
            if (row.manager.isNullOrBlank() && defaultManager != null) row.copy(manager = defaultManager) else row
        }
    }

    /** Personal items are manager-scoped and add only rows the Core task pages do not already carry. */
    private suspend fun readPersonalTodos(target: String?, coreIds: Set<String>): List<ExternalTodoInfo> {
        val owner = target ?: ManagerRoster.ASSISTANT_MANAGER
        val path = buildApiPath(listOf("modules", PersonalTodosModule.ID, "items"))
        val obj = try {
            callJsonObject(path, managerOverride = target)
        } catch (failure: HubFailure) {
            // Router-standard 404/405 or 501 means the optional module is not served. Any other failure, including
            // a handler's business 404, 403, 409, 5xx or timeout, must not be mistaken for "module off".
            if (failure.isPersonalRouteAbsent()) return emptyList()
            throw failure
        }
        val items = when (val value = obj["items"]) {
            null -> return emptyList()
            is JsonArray -> value
            else -> throw HubFailure(HubError.Protocol)
        }
        val decoded = items.map { element ->
            val row = element.dtoObject()
            ExternalPersonalTodo(
                id = row.requiredString("id"),
                title = row.stringOrDefault("title", ""),
                doneAt = row.optionalString("done_at"),
                somedayUntil = row.optionalString("someday_until"),
                scheduleOnly = row.booleanOrDefault("schedule_only", false),
            )
        }
        checkScope()
        return decoded.mapNotNull { item ->
            // A schedule-only item is the Personal projection of a Core task; including it would duplicate that row.
            if (item.scheduleOnly || item.id in coreIds) null else item.toExternalTodoInfo(owner)
        }
    }

    private suspend fun decodeExternalTodos(list: JsonArray): List<ExternalTodoInfo> {
        val decoded = withContext(dispatcher) {
            try {
                JsonCodec.decodeFromJsonElement(ListSerializer(ExternalTodoInfo.serializer()), list)
            } catch (error: SerializationException) {
                throw HubFailure(HubError.Protocol, cause = error)
            }
        }
        checkScope()
        return decoded
    }

    private fun parseCoreTaskPage(obj: JsonObject): ExternalCoreTaskPage {
        val tasks = when (val value = obj["tasks"]) {
            null -> emptyList()
            is JsonArray -> value.map { element ->
                val row = element.dtoObject()
                ExternalCoreTodo(
                    id = row.requiredString("id"),
                    manager = row.optionalString("manager"),
                    title = row.stringOrDefault("title", ""),
                    phase = row.optionalString("phase"),
                    doneAt = row.optionalString("done_at"),
                    cancelledAt = row.optionalString("cancelled_at"),
                    directionId = row.optionalString("direction_id"),
                    effectiveDirectionId = row.optionalString("effective_direction_id"),
                )
            }
            else -> throw HubFailure(HubError.Protocol)
        }
        return ExternalCoreTaskPage(
            tasks = tasks,
            nextCursor = obj.optionalString("next_cursor"),
        )
    }

    private fun JsonElement.dtoObject(): JsonObject =
        this as? JsonObject ?: throw HubFailure(HubError.Protocol)

    private fun JsonObject.requiredString(name: String): String {
        if (!containsKey(name) || this[name] is JsonNull) throw HubFailure(HubError.Protocol)
        return optionalString(name) ?: throw HubFailure(HubError.Protocol)
    }

    private fun JsonObject.stringOrDefault(name: String, default: String): String =
        if (containsKey(name)) requiredString(name) else default

    private fun JsonObject.optionalString(name: String): String? {
        val value = this[name] ?: return null
        if (value is JsonNull) return null
        val primitive = value as? JsonPrimitive ?: throw HubFailure(HubError.Protocol)
        if (!primitive.isString) throw HubFailure(HubError.Protocol)
        return primitive.content
    }

    private fun JsonObject.booleanOrDefault(name: String, default: Boolean): Boolean {
        if (!containsKey(name)) return default
        val primitive = this[name] as? JsonPrimitive ?: throw HubFailure(HubError.Protocol)
        return primitive.booleanOrNull ?: throw HubFailure(HubError.Protocol)
    }

    private fun ExternalCoreTodo.toExternalTodoInfo(defaultManager: String?): ExternalTodoInfo = ExternalTodoInfo(
        id = id,
        title = title,
        doneAt = doneAt?.takeIf(String::isNotBlank),
        cancelledAt = cancelledAt?.takeIf(String::isNotBlank),
        status = if (phase?.trim() == "cancelled") "cancelled" else null,
        manager = manager?.trim()?.takeIf(String::isNotEmpty) ?: defaultManager ?: ManagerRoster.ASSISTANT_MANAGER,
        directionId = directionId?.takeIf(String::isNotBlank),
        effectiveDirectionId = effectiveDirectionId?.takeIf(String::isNotBlank),
        view = coreTodoView(phase),
    )

    private fun ExternalPersonalTodo.toExternalTodoInfo(owner: String): ExternalTodoInfo {
        val done = !doneAt.isNullOrBlank()
        val someday = !somedayUntil.isNullOrBlank()
        val phase = when {
            done -> "done"
            someday -> "someday"
            else -> "todo"
        }
        return ExternalTodoInfo(
            id = id,
            title = title,
            doneAt = doneAt?.takeIf(String::isNotBlank),
            manager = owner,
            somedayUntil = somedayUntil?.takeIf(String::isNotBlank),
            view = ExternalTodoView(section = phase, phase = phase),
        )
    }

    /** Maps the closed Core execution phases onto the legacy To-do view vocabulary the pickers understand. */
    private fun coreTodoView(rawPhase: String?): ExternalTodoView = when (rawPhase?.trim()) {
        "needs_you" -> ExternalTodoView(section = "needs_you", phase = "needs_you")
        "working" -> ExternalTodoView(section = "working", phase = "working")
        "waiting" -> ExternalTodoView(section = "waiting", phase = "waiting")
        "pending_review", "ready" -> ExternalTodoView(section = "just_finished", phase = "ready")
        "someday" -> ExternalTodoView(section = "someday", phase = "someday")
        "done", "cancelled" -> ExternalTodoView(section = "done", phase = "done")
        else -> ExternalTodoView(section = "todo", phase = "todo")
    }

    /** A router pre-handler miss/method mismatch is the only failure that permits one legacy ledger read. */
    private fun HubFailure.allowsLegacyTodosFallback(): Boolean = isProvenPreHandlerRouteAbsent()

    /** The same strict pre-handler proof used by the task twin reads; a domain sentence with `not_found` is not a miss. */
    private fun HubFailure.isProvenPreHandlerRouteAbsent(): Boolean {
        if (status == 404) {
            val standardMessage = message.trim() in ROUTER_STANDARD_NOT_FOUND_MESSAGES ||
                body?.trim().orEmpty() in ROUTER_STANDARD_NOT_FOUND_MESSAGES
            if (code.isNullOrEmpty()) return standardMessage
            return code == ROUTER_NOT_FOUND_CODE && standardMessage
        }
        if (status != 405) return false
        if (code.isNullOrEmpty()) return body?.trim() == ROUTER_PLAIN_METHOD_NOT_ALLOWED
        return code == ROUTER_METHOD_NOT_ALLOWED_CODE &&
            message.trim() in ROUTER_STANDARD_METHOD_NOT_ALLOWED_MESSAGES
    }

    private fun HubFailure.isPersonalRouteAbsent(): Boolean =
        status == 501 || isProvenPreHandlerRouteAbsent()

    override suspend fun readDirectionDetail(
        id: String,
        before: String?,
        limit: Int?,
    ): DirectionDetailRead {
        val cleanId = id.trim()
        require(cleanId.isNotEmpty() && cleanId != "." && cleanId != "..") { "Invalid direction id" }
        val path = buildApiPath(
            listOf("assistant", "directions", cleanId),
            buildMap {
                before?.trim()?.takeIf { it.isNotEmpty() }?.let { put("before", it) }
                limit?.takeIf { it > 0 }?.let { put("limit", it.toString()) }
            },
        )
        return decode(callRaw(path))
    }

    override suspend fun renameDirection(id: String, name: String): String {
        val cleanId = id.trim()
        require(cleanId.isNotEmpty() && cleanId != "." && cleanId != "..") { "Invalid direction id" }
        val cleanName = name.trim().replace(WHITESPACE_REGEX, " ")
        require(cleanName.isNotEmpty()) { "Direction name cannot be blank" }
        val obj = callJsonObject(
            buildApiPath(listOf("assistant", "directions", cleanId, "name")),
            method = "PUT",
            body = buildJsonObject { put("name", cleanName) },
        )
        return (obj["name"] as? JsonPrimitive)?.contentOrNull ?: cleanName
    }

    override suspend fun updateDirectionNotes(
        id: String,
        notes: String,
        notesAt: String?,
    ): DirectionNotesResult {
        val cleanId = id.trim()
        require(cleanId.isNotEmpty() && cleanId != "." && cleanId != "..") { "Invalid direction id" }
        val payload = buildJsonObject {
            put("notes", notes)
            put("notes_at", notesAt?.let(::JsonPrimitive) ?: JsonNull)
        }
        val text = try {
            callRaw(
                buildApiPath(listOf("assistant", "directions", cleanId, "notes")),
                method = "PUT",
                body = payload,
            )
        } catch (failure: HubFailure) {
            if (failure.status == 409) {
                val obj = failure.body?.let { raw ->
                    runCatching { JsonCodec.parseToJsonElement(raw).jsonObject }.getOrNull()
                }
                val code = failure.code ?: (obj?.get("code") as? JsonPrimitive)?.contentOrNull
                if (code == "notes_changed") {
                    val msg = (obj?.get("error") as? JsonPrimitive)?.contentOrNull?.takeIf(String::isNotBlank)
                        ?: failure.message.takeIf(String::isNotBlank)
                        ?: "Direction notes changed elsewhere"
                    val curNotes = (obj?.get("notes") as? JsonPrimitive)?.contentOrNull.orEmpty()
                    val curAt = (obj?.get("notes_at") as? JsonPrimitive)?.contentOrNull
                    throw DirectionNotesConflictException(msg, curNotes, curAt)
                }
            }
            throw failure
        }
        if (text.isBlank()) return DirectionNotesResult()
        return decode(text)
    }

    override suspend fun fileSessionToDirection(
        machineId: String,
        sessionId: String,
        direction: String?,
    ): DirectionFilingResult {
        val rawMachine = GroupKeys.raw(machineId.trim())
        val cleanSid = sessionId.trim()
        require(rawMachine.isNotEmpty() && rawMachine != "." && rawMachine != "..") { "Invalid machine id" }
        require(cleanSid.isNotEmpty() && cleanSid != "." && cleanSid != "..") { "Invalid session id" }
        val payload = buildJsonObject {
            put("direction", direction?.let(::JsonPrimitive) ?: JsonNull)
        }
        val text = callRaw(
            buildApiPath(listOf("assistant", "sessions", rawMachine, cleanSid, "direction")),
            method = "PUT",
            body = payload,
        )
        if (text.isBlank()) return DirectionFilingResult()
        return decode(text)
    }

    companion object {
        private val JSON_MEDIA_TYPE = "application/json; charset=utf-8".toMediaType()
        private val WHITESPACE_REGEX = Regex("\\s+")

        private const val TASKS_OWNER_ROWS_HEADER = "X-Persona-Tasks-Owner-Rows"
        private const val TASK_OWNER_ROWS_HEADER_SINGULAR = "X-Persona-Task-Owner-Rows"
        private const val TASK_OWNER_ROWS_INCLUDE = "owner_rows"
        private const val TASK_PAGE_LIMIT = "100"
        private const val ROUTER_NOT_FOUND_CODE = "not_found"
        private const val ROUTER_METHOD_NOT_ALLOWED_CODE = "method_not_allowed"
        private const val ROUTER_PLAIN_METHOD_NOT_ALLOWED = "Method Not Allowed"

        // The hub router's exact standard status text (localized by the request language), never a handler's
        // domain sentence. These are the only 405 answers that prove no business handler ran.
        private val ROUTER_STANDARD_METHOD_NOT_ALLOWED_MESSAGES = setOf(
            ROUTER_PLAIN_METHOD_NOT_ALLOWED,
            "This operation is not supported.",
            "当前操作不受支持。", // i18n-ignore: hub router zh-Hans standard 405 body
            "この操作はサポートされていません。", // i18n-ignore: hub router ja standard 405 body
        )

        private fun canonicalBatchKey(ref: ExternalRef): String = buildJsonArray {
            add(kotlinx.serialization.json.JsonPrimitive(ref.provider))
            add(kotlinx.serialization.json.JsonPrimitive(ref.channel.orEmpty()))
            add(kotlinx.serialization.json.JsonPrimitive(ref.container?.kind.orEmpty()))
            add(kotlinx.serialization.json.JsonPrimitive(ref.container?.id.orEmpty()))
            add(kotlinx.serialization.json.JsonPrimitive(ref.item?.kind.orEmpty()))
            add(kotlinx.serialization.json.JsonPrimitive(ref.item?.id.orEmpty()))
        }.toString()

        private fun buildApiPath(segments: List<String>, query: Map<String, String> = emptyMap()): String {
            val url = HttpUrl.Builder()
                .scheme("https")
                .host("example.com")
                .addPathSegment("api")
                .addPathSegment("v1")
                .apply {
                    segments.forEach(::addPathSegment)
                    query.forEach { (k, v) -> addQueryParameter(k, v) }
                }
                .build()
            val encodedQuery = url.encodedQuery
            return if (encodedQuery != null) "${url.encodedPath}?$encodedQuery" else url.encodedPath
        }

        private fun fixedExecutor(
            baseUrl: String,
            token: String,
            client: OkHttpClient,
        ): suspend (String, String, RequestBody?, Map<String, String>) -> Response {
            val base = baseUrl.toHttpUrl().also {
                require(it.username.isEmpty() && it.password.isEmpty() && it.query == null && it.fragment == null)
            }
            val http = client.newBuilder()
                .followRedirects(false)
                .followSslRedirects(false)
                .retryOnConnectionFailure(false)
                .build()
            return { path, method, body, headers ->
                val url = base.hubUrl(path).withRequestManager()
                val req = Request.Builder()
                    .url(url)
                    .header("Authorization", "Bearer $token")
                    .apply { headers.forEach { (name, value) -> header(name, value) } }
                    .method(method, body)
                    .build()
                http.newCall(req).awaitResponse()
            }
        }
    }
}
