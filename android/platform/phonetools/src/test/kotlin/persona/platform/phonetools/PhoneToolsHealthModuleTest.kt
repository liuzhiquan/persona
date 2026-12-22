package persona.platform.phonetools

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.receiveAsFlow
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestDispatcher
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.test.setMain
import kotlinx.serialization.json.JsonObject
import org.junit.After
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import persona.core.contracts.Hello
import persona.core.contracts.HubScope
import persona.core.contracts.ServerEvent
import persona.core.contracts.api.ConnectionState
import persona.core.contracts.api.HubConnection
import persona.core.contracts.api.PhoneToolCall
import persona.core.contracts.api.PhoneToolResult
import persona.core.contracts.api.PhoneToolSpec
import persona.core.contracts.api.PhoneToolsTransport
import persona.core.contracts.api.SocketHello
import kotlin.coroutines.ContinuationInterceptor

@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(AndroidJUnit4::class)
@Config(sdk = [35])
class PhoneToolsHealthModuleTest {
    private class FakeTransport : PhoneToolsTransport {
        private val incoming = Channel<PhoneToolCall>(capacity = Channel.UNLIMITED)
        override val calls: Flow<PhoneToolCall> = incoming.receiveAsFlow()
        val registered = mutableListOf<List<String>>()
        override fun discardPending() {}
        override fun register(deviceId: String, deviceName: String, simulator: Boolean, tools: List<PhoneToolSpec>): Boolean {
            registered += tools.map { it.name }
            return true
        }
        override fun result(callId: String, result: PhoneToolResult): Boolean = true
    }

    private class FakeConnection(initialHello: SocketHello?) : HubConnection {
        override val state = MutableStateFlow(ConnectionState.Online)
        override val currentHello = MutableStateFlow(initialHello)
        override val events = MutableSharedFlow<ServerEvent>(extraBufferCapacity = 16)
        override fun reconnect() {}
        override fun send(message: JsonObject): Boolean = true
    }

    @After
    fun tearDown() = Dispatchers.resetMain()

    @Test
    fun healthModuleTransitionsStayFailClosedBeforeHandshakeDisconnectSwitchAndOnOlderHubs() = runTest {
        val scheduler = (coroutineContext[ContinuationInterceptor] as TestDispatcher).scheduler
        Dispatchers.setMain(StandardTestDispatcher(scheduler))
        val parentScope = CoroutineScope(coroutineContext + SupervisorJob())
        // 1. Start UNCONNECTED (null hello before first handshake).
        val connection = FakeConnection(null)
        val transport = FakeTransport()
        val context = ApplicationProvider.getApplicationContext<Context>()
        val runtime = PhoneToolsRuntime(
            context = context,
            hubScope = HubScope("health-gate-test", "gen-1"),
            deviceId = "device-health-test",
            connection = connection,
            transport = transport,
            parentScope = parentScope,
            simulator = true,
            executeOverride = { name, _ -> PhoneToolResult.text("ran $name", false) },
        )
        try {
            runtime.settings.setEnabled(PhoneSource.Health, true)
            runtime.settings.setEnabled(PhoneSource.Calendar, true)
            advanceUntilIdle()

            // Stage 1: Not yet handshaked -> fail-closed, saved Health toggle preserved.
            assertFalse("must stay off before first handshake", runtime.healthModuleActive.value)
            assertTrue(PhoneSource.Health in runtime.settings.enabled.value)
            assertFalse("phone_health_summary" in runtime.registry.enabledSpecs().map { it.name })

            // Stage 2: Connected publishing hub WITHOUT module.health -> off & direct call refused.
            connection.currentHello.value = SocketHello(1L, Hello(features = listOf("modules", "module.voice")))
            advanceUntilIdle()
            assertFalse(runtime.healthModuleActive.value)
            assertFalse("phone_health_summary" in runtime.registry.enabledSpecs().map { it.name })
            assertFalse("phone_workouts_list" in runtime.registry.enabledSpecs().map { it.name })
            assertTrue(runtime.registry.call(PhoneToolCall("call-off", "phone_health_summary", JsonObject(emptyMap()))).isError)

            // Stage 3: Disconnect (null hello) -> stays fail-closed (never flips to true).
            connection.currentHello.value = null
            advanceUntilIdle()
            assertFalse("must stay off during disconnect", runtime.healthModuleActive.value)

            // Stage 4: Reconnect WITH module.health -> automatically restored because saved setting was preserved.
            connection.currentHello.value = SocketHello(2L, Hello(features = listOf("modules", "module.health")))
            advanceUntilIdle()
            assertTrue(runtime.healthModuleActive.value)
            assertTrue("phone_health_summary" in runtime.registry.enabledSpecs().map { it.name })

            // Stage 5: Switch from enabled -> disconnect -> disabled -> immediately off on disconnect & stays off.
            connection.currentHello.value = null
            advanceUntilIdle()
            assertFalse("must turn off on disconnect/switch", runtime.healthModuleActive.value)
            connection.currentHello.value = SocketHello(3L, Hello(features = listOf("modules")))
            advanceUntilIdle()
            assertFalse(runtime.healthModuleActive.value)
            assertFalse("phone_health_summary" in runtime.registry.enabledSpecs().map { it.name })

            // Stage 6: Older hub WITHOUT `modules` marker -> health stays off (cannot opt in).
            connection.currentHello.value = SocketHello(4L, Hello(features = listOf("file_upload")))
            advanceUntilIdle()
            assertFalse("older hub without modules marker must not auto-enable health", runtime.healthModuleActive.value)
            assertFalse("phone_health_summary" in runtime.registry.enabledSpecs().map { it.name })
            assertTrue(PhoneSource.Health in runtime.settings.enabled.value)
        } finally {
            runtime.close()
            parentScope.cancel()
        }
    }
}
