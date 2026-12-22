package persona.module.voice

import androidx.test.ext.junit.runners.AndroidJUnit4
import java.io.IOException
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config

/** #33179 on Android: local barge-in, the echo cancellation said to the extension, and a dropped call coming back. */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(AndroidJUnit4::class)
@Config(sdk = [35])
class VoiceSessionRecoveryTest {
    /** 3 seconds of 20 ms frames, as the web client keeps. */
    private val heldFrames = 150
    private val scope = TestScope(StandardTestDispatcher())
    private var now = 0L
    private val extensions = FakeExtensions()
    private val audio = FakeAudio()
    private val text = voiceText()

    private fun session(protocol: Int = 1, target: VoiceTarget? = null) = VoiceSession(
        extensions, "voice", voice = "soft", model = null, audio = audio, text = text,
        protocol = protocol, target = target, externalScope = scope, nowMs = { now },
    )

    private fun VoiceSession.live(ready: String = Ready): VoiceSession = apply {
        start()
        extensions.extension.onOpen()
        extensions.extension.onText(ready)
    }

    /** One 20 ms frame of 16 kHz PCM16 at a constant sample [value]. */
    private fun frame(value: Int): ByteArray = ByteArray(640).also {
        for (i in 0 until 320) { it[2 * i] = (value and 0xff).toByte(); it[2 * i + 1] = (value shr 8 and 0xff).toByte() }
    }

    private fun talk(frames: Int, value: Int = 3000) = repeat(frames) { frame(value).let { f -> audio.listener!!.onFrame(f, f.size, 0.5f) } }

    private fun interrupts() = extensions.socket.texts.count { it == InterruptFrame }

    // Barge-in

    @Test fun talkingOverTheVoiceCutsItOffHereAtOnce() {
        audio.echo = true
        val call = session().live()
        audio.listener!!.onSpeaking(true)
        talk(14)
        assertEquals("Not before 300 ms", 0, interrupts())
        talk(1)
        assertEquals(1, interrupts())
        assertEquals("What was queued goes at once", 1, audio.clears)
        talk(14)
        assertEquals("The next stretch starts from nothing", 1, interrupts())
        call.stop()
    }

    @Test fun noBargeInWithoutConfirmedEchoCancellationOrWhileMutedOrQuiet() {
        for (echo in listOf(null, false)) {
            audio.echo = echo
            val call = session().live()
            audio.listener!!.onSpeaking(true)
            talk(30)
            assertEquals("Echo cancellation $echo: the voice's own sound could cut it off", 0, interrupts())
            call.stop()
        }
        audio.echo = true
        val call = session().live()
        talk(30)
        assertEquals("Nothing playing: nothing to cut", 0, interrupts())
        audio.listener!!.onSpeaking(true)
        call.setMuted(true)
        talk(30)
        assertEquals("Muted", 0, interrupts())
        call.setMuted(false)
        talk(30, value = 5)
        assertEquals("Quiet", 0, interrupts())
        call.stop()
    }

    @Test fun theCutRepliesAudioStillOnItsWayIsNotPlayedUntilTheExtensionClears() {
        audio.echo = true
        val call = session().live()
        audio.listener!!.onSpeaking(true)
        talk(15)
        extensions.extension.onBinary(byteArrayOf(1, 1))
        assertTrue("In flight when the cut was made", audio.played.isEmpty())
        extensions.extension.onText("""{"type":"clear"}""")
        extensions.extension.onBinary(byteArrayOf(2, 2))
        assertArrayEquals("After the extension's clear: the next reply", byteArrayOf(2, 2), audio.played.single())

        call.interrupt() // the button does the same
        extensions.extension.onBinary(byteArrayOf(3, 3))
        assertEquals(1, audio.played.size)
        now += VoiceSession.PcmCutMaxMs
        extensions.extension.onBinary(byteArrayOf(4, 4))
        assertArrayEquals("An extension that never clears: plays again after 2 s", byteArrayOf(4, 4), audio.played.last())
        call.stop()
    }

    // Echo cancellation

    @Test fun echoCancellationIsSaidOnceTheMicrophoneIsOpenOnProtocol2() {
        audio.echo = true
        val call = session(protocol = 2, target = VoiceTarget("m", "s")).live("""{"type":"ready","protocol":2}""")
        assertEquals("""{"type":"audio_capabilities","echo_cancellation":true}""", extensions.socket.texts.last())
        extensions.extension.onText("""{"type":"ready","protocol":2}""")
        assertEquals("Once", 1, extensions.socket.texts.count { it.contains("audio_capabilities") })
        call.stop()

        audio.echo = false
        val older = session().live()
        assertFalse("Protocol 1 has no audio_capabilities", extensions.socket.texts.any { it.contains("audio_capabilities") })
        older.stop()

        audio.echo = null
        session(protocol = 2, target = VoiceTarget("m", "s")).live("""{"type":"ready","protocol":2}""").stop()
        assertFalse("Not known: not said", extensions.socket.texts.any { it.contains("audio_capabilities") })
    }

    @Test fun streamingSpeechNeedsNoTapWhenEchoIsCancelled() {
        audio.echo = true
        val call = session().live("""{"type":"ready","streaming_tts":true}""")
        assertFalse(call.state.value.mustTapToInterrupt)
        call.stop()
    }

    // Reconnect

    @Test fun aDropMidCallReconnectsWithTheCallsCaptionsAndEchoCancellation() {
        audio.echo = true
        val call = session(protocol = 2, target = VoiceTarget("m", "s")).live("""{"type":"ready","protocol":2}""")
        val first = extensions.extension
        first.onText("""{"type":"transcript","id":"u1","role":"user","text":"几点开会","final":true}""")
        audio.listener!!.onSpeaking(true)
        extensions.extension.onBinary(byteArrayOf(9, 9))
        val clearsBefore = audio.clears
        first.onClosed(1001, "going away")

        assertEquals(VoiceState.Phase.Connecting, call.state.value.phase)
        assertTrue(call.state.value.reconnecting)
        assertNull("Not an error yet", call.state.value.error)
        assertEquals("重新连接中…", statusText(call.state.value, text))
        assertEquals("What the old voice still had to say is dropped", clearsBefore + 1, audio.clears)
        assertEquals(1, extensions.sockets.size)
        scope.advanceTimeBy(999); scope.runCurrent()
        assertEquals("Not before 1 s", 1, extensions.sockets.size)
        scope.advanceTimeBy(1); scope.runCurrent()
        assertEquals(2, extensions.sockets.size)

        first.onText("""{"type":"transcript","id":"x","role":"user","text":"旧连接","final":true}""")
        first.onClosed(1001, "")
        assertEquals("The old connection is not listened to", 1, call.state.value.lines.size)

        talk(3)
        assertTrue("Nothing goes up before the new connection is ready", extensions.socket.frames.isEmpty())
        extensions.extension.onOpen()
        assertEquals(
            """{"type":"start","protocol":2,"target":{"machine_id":"m","session_id":"s"},""" +
                """"history":[{"role":"user","text":"几点开会"}],"voice":"soft","echo_cancellation":true}""",
            extensions.socket.texts.single(),
        )
        extensions.extension.onText("""{"type":"ready","protocol":2}""")
        assertEquals(VoiceState.Phase.Live, call.state.value.phase)
        assertFalse(call.state.value.reconnecting)
        assertEquals("The microphone and player keep going", 1, audio.starts)
        assertEquals(0, audio.stops)
        assertFalse("Its start already said it", extensions.socket.texts.any { it.contains("audio_capabilities") })
        assertEquals("What was said in the gap goes first", 3, extensions.socket.frames.size)
        talk(1, value = 7)
        assertEquals(4, extensions.socket.frames.size)
        assertArrayEquals("Then the microphone as it goes", frame(7), extensions.socket.frames.last())
        assertTrue("Same rates: the audio is not opened again", audio.restarts.isEmpty())
        call.stop()
    }

    @Test fun onlyTheLastThreeSecondsOfTheGapAreKept() {
        val call = session().live()
        extensions.extension.onClosed(1001, "")
        repeat(heldFrames + 50) { i -> frame(i).let { f -> audio.listener!!.onFrame(f, f.size, 0f) } }
        scope.advanceTimeBy(1_000); scope.runCurrent()
        extensions.extension.onOpen()
        extensions.extension.onText(Ready)
        val sent = extensions.socket.frames
        assertEquals(heldFrames, sent.size)
        assertArrayEquals("The oldest kept is 3 s before ready", frame(50), sent.first())
        assertArrayEquals(frame(heldFrames + 49), sent.last())
        call.stop()
    }

    @Test fun mutingWhileReconnectingSilencesWhatWasSaidBeforeIt() {
        val call = session().live()
        extensions.extension.onClosed(1001, "")
        talk(2)
        call.setMuted(true)
        talk(1)
        call.setMuted(false)
        talk(1, value = 7)
        scope.advanceTimeBy(1_000); scope.runCurrent()
        extensions.extension.onOpen()
        extensions.extension.onText(Ready)
        assertEquals("The timing is kept", 4, extensions.socket.frames.size)
        extensions.socket.frames.take(3).forEach { assertArrayEquals(ByteArray(640), it) }
        assertArrayEquals(frame(7), extensions.socket.frames.last())
        call.stop()
    }

    @Test fun aLaterConnectionsCaptionsNeverRestateAnEarlierOnes() {
        val call = session(protocol = 2, target = VoiceTarget("m", "s")).live("""{"type":"ready","protocol":2}""")
        extensions.extension.onText("""{"type":"transcript","id":"u1","role":"user","text":"几点开会","final":true}""")
        extensions.extension.onText("""{"type":"transcript","id":"a1","role":"assistant","text":"三点","final":true}""")
        extensions.extension.onClosed(1001, "")
        scope.advanceTimeBy(1_000); scope.runCurrent()
        extensions.extension.onOpen()
        extensions.extension.onText("""{"type":"ready","protocol":2}""")
        // The new conversation numbers its lines from u1/a1 again.
        extensions.extension.onText("""{"type":"transcript","id":"a1","role":"assistant","text":"还有别的吗","final":true}""")
        extensions.extension.onText("""{"type":"transcript","id":"u1","role":"user","text":"没了","final":true,"before":"a1"}""")
        assertEquals(listOf("几点开会", "三点", "没了", "还有别的吗"), call.state.value.lines.map { it.text })

        extensions.extension.onClosed(1001, "")
        scope.advanceTimeBy(1_000); scope.runCurrent()
        extensions.extension.onOpen()
        val start = extensions.socket.texts.single()
        assertTrue("The next history has every line", listOf("几点开会", "三点", "没了", "还有别的吗").all { start.contains(it) })
        call.stop()
    }

    @Test fun aRestartedExtensionAskingForOtherRatesGetsThem() {
        val call = session().live()
        extensions.extension.onClosed(1001, "")
        talk(3)
        scope.advanceTimeBy(1_000); scope.runCurrent()
        extensions.extension.onOpen()
        extensions.extension.onText("""{"type":"ready","input_rate":24000,"output_rate":16000}""")
        assertEquals(listOf(24000 to 16000), audio.restarts)
        assertEquals(1, audio.starts)
        assertEquals("What was said in the gap still goes, at the new rate: 20 ms is 480 samples", List(3) { 960 },
            extensions.socket.frames.map { it.size })
        val middle = extensions.socket.frames[1]
        assertArrayEquals("The same sound", ByteArray(960) { frame(3000)[it % 2] }, middle)
        assertEquals(VoiceState.Phase.Live, call.state.value.phase)
        val f = ByteArray(960) // 20 ms at 24 kHz
        audio.listener!!.onFrame(f, f.size, 0f)
        assertEquals(4, extensions.socket.frames.size)
        call.stop()
    }

    @Test fun theAvatarsVoiceIsDecodedAtTheNewRateAfterAConnectionWithoutTheAvatar() {
        val opened = mutableListOf<Int>()
        val closed = mutableListOf<Int>()
        val call = VoiceSession(
            extensions, "voice", voice = "soft", model = null, audio = audio, text = text,
            protocol = 2, target = VoiceTarget("m", "s"), avatarOffer = VoiceAvatarOffer(),
            externalScope = scope, nowMs = { now },
            opusDecoderFactory = { rate ->
                opened += rate
                object : OpusAudioDecoder {
                    override fun decode(packet: VoiceOpusPacket): DecodedOpusAudio? = null
                    override fun reset() = Unit
                    override fun close() { closed += rate }
                }
            },
        )
        fun ready(rate: Int, avatar: String = "") = """{"type":"ready","protocol":2,"output_rate":$rate$avatar}"""
        val avatar = ""","features":["avatar"],"avatar":{"state":"starting","token":"tok-1","poster":"abcd1234abcd1234","video":{"width":448,"height":768}}"""
        fun reconnect(ready: String) {
            extensions.extension.onClosed(1001, "")
            scope.advanceTimeBy(1_000); scope.runCurrent()
            extensions.extension.onOpen()
            extensions.extension.onText(ready)
        }
        call.live(ready(24_000, avatar))
        assertEquals(listOf(24_000), opened)
        reconnect(ready(16_000))
        reconnect(ready(16_000, avatar))
        assertEquals("Not the decoder of the old rate again", listOf(24_000, 16_000), opened)
        assertEquals(listOf(24_000), closed)
        call.stop()
        assertEquals(listOf(24_000, 16_000), closed)
    }

    @Test fun audioThatDoesNotOpenAgainAtTheNewRatesEndsTheCall() {
        val failing = session().live()
        extensions.extension.onClosed(1001, "")
        scope.advanceTimeBy(1_000); scope.runCurrent()
        audio.opens = false
        extensions.extension.onOpen()
        extensions.extension.onText("""{"type":"ready","input_rate":48000}""")
        assertEquals(VoiceState.Phase.Ended, failing.state.value.phase)
        assertEquals(text.microphone, failing.state.value.error)
    }

    @Test fun threeFailedTriesEndTheCallAsBefore() {
        val call = session().live()
        extensions.extension.onFailure(IOException("Broken pipe"), null)
        for ((i, wait) in VoiceSession.RetryDelaysMs.withIndex()) {
            scope.advanceTimeBy(wait); scope.runCurrent()
            assertEquals(i + 2, extensions.sockets.size)
            assertEquals(VoiceState.Phase.Connecting, call.state.value.phase)
            extensions.extension.onFailure(IOException("Failed to connect"), null)
        }
        assertEquals(VoiceState.Phase.Ended, call.state.value.phase)
        assertEquals(text.restarted, call.state.value.error)
        assertEquals(1, audio.stops)
        scope.advanceTimeBy(60_000); scope.runCurrent()
        assertEquals("Nothing more is tried", 4, extensions.sockets.size)
    }

    @Test fun aCallThatComesBackHasItsTriesAgain() {
        val call = session().live()
        repeat(5) {
            extensions.extension.onClosed(1006, "")
            scope.advanceTimeBy(VoiceSession.RetryDelaysMs.first()); scope.runCurrent()
            extensions.extension.onOpen()
            extensions.extension.onText(Ready)
            assertEquals(VoiceState.Phase.Live, call.state.value.phase)
        }
        call.stop()
    }

    @Test fun aRetryThatNeverSaysReadyIsGivenUp() {
        val call = session().live()
        extensions.extension.onClosed(1001, "")
        scope.advanceTimeBy(1_000); scope.runCurrent()
        extensions.extension.onOpen()
        val stuck = extensions.socket
        scope.advanceTimeBy(VoiceSession.ReadyTimeoutMs); scope.runCurrent()
        assertEquals(1000 to "bye", stuck.closed)
        scope.advanceTimeBy(4_000); scope.runCurrent()
        assertEquals("The second try", 3, extensions.sockets.size)
        call.stop()
    }

    @Test fun aConnectThatThrowsWhileRetryingCountsAsATry() {
        val call = session().live()
        extensions.extension.onClosed(1001, "")
        extensions.connectError = IOException("no route")
        scope.advanceTimeBy(1_000); scope.runCurrent()
        assertEquals(VoiceState.Phase.Connecting, call.state.value.phase)
        extensions.connectError = null
        scope.advanceTimeBy(4_000); scope.runCurrent()
        assertEquals(2, extensions.sockets.size)
        call.stop()
    }

    @Test fun whatEndsACallOnPurposeIsNeverRetried() {
        val normal = session().live()
        extensions.extension.onClosed(1000, "")
        assertEquals(VoiceState.Phase.Ended, normal.state.value.phase)

        val fatal = session().live()
        extensions.extension.onText("""{"type":"error","message":"模型服务不可用","fatal":true}""")
        extensions.extension.onClosed(1008, "")
        assertEquals("模型服务不可用", fatal.state.value.error)

        val refused = session().live()
        extensions.extension.onFailure(IOException("Expected HTTP 101 response but was '401 Unauthorized'"), 401)
        assertEquals(VoiceState.Phase.Ended, refused.state.value.phase)

        val neverLive = session()
        neverLive.start()
        extensions.extension.onClosed(1001, "")
        assertEquals("Not live yet: as before", VoiceState.Phase.Ended, neverLive.state.value.phase)

        val sockets = extensions.sockets.size
        scope.advanceTimeBy(60_000); scope.runCurrent()
        assertEquals(sockets, extensions.sockets.size)
    }

    @Test fun stoppingWhileWaitingToRetryStopsIt() {
        val call = session().live()
        extensions.extension.onClosed(1001, "")
        call.stop()
        scope.advanceTimeBy(60_000); scope.runCurrent()
        assertEquals(1, extensions.sockets.size)
        assertEquals(VoiceState.Phase.Ended, call.state.value.phase)
        assertFalse(call.state.value.reconnecting)
    }
}
