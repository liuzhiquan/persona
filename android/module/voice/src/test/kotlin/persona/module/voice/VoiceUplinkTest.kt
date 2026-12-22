package persona.module.voice

import kotlin.math.PI
import kotlin.math.abs
import kotlin.math.sin
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** The microphone's held audio at another rate keeps its duration and its pitch. */
class VoiceUplinkTest {
    private fun tone(rate: Int, hz: Int, frames: Int): List<ByteArray> = List(frames) { f ->
        ByteArray(rate / 50 * 2).also { bytes ->
            for (i in 0 until rate / 50) {
                val v = (10_000 * sin(2 * PI * hz * (f * (rate / 50) + i) / rate)).toInt()
                bytes[2 * i] = v.toByte()
                bytes[2 * i + 1] = (v shr 8).toByte()
            }
        }
    }

    private fun samples(frames: List<ByteArray>) = frames.flatMap { f ->
        List(f.size / 2) { ((f[2 * it + 1].toInt() shl 8) or (f[2 * it].toInt() and 0xff)) }
    }

    @Test fun anotherRateKeepsDurationAndPitch() {
        for ((from, to) in listOf(16_000 to 24_000, 24_000 to 16_000, 48_000 to 16_000, 16_000 to 44_100)) {
            val out = reframePcm(tone(from, 440, 50), from, to)
            assertEquals("$from to $to", List(50) { to / 50 * 2 }, out.map { it.size })
            val expected = samples(tone(to, 440, 50))
            val got = samples(out)
            // Away from the ends, where the filter reaches into silence.
            val worst = (to / 50 until got.size - to / 50).maxOf { abs(got[it] - expected[it]) }
            assertTrue("$from to $to is off by $worst", worst < 150)
        }
    }

    @Test fun goingDownDoesNotFoldHighSoundsIntoTheSpeech() {
        val got = samples(reframePcm(tone(48_000, 11_000, 50), 48_000, 16_000))
        assertTrue(got.subList(320, got.size - 320).all { abs(it) < 50 })
    }

    @Test fun framesRecordedBeforeTheMicrophoneOpenedAgainGoAtTheRateAskedFor() {
        val socket = FakeSocket()
        val uplink = VoiceUplink()
        uplink.open(24_000, socket)
        val old = tone(16_000, 440, 1).single()
        uplink.push(old, old.size, 16_000)
        assertEquals(960, socket.frames.single().size)
    }
}
