package persona.module.voice

import kotlin.math.PI
import kotlin.math.ceil
import kotlin.math.cos
import kotlin.math.floor
import kotlin.math.roundToInt
import kotlin.math.sin

/**
 * Where the microphone's frames go (docs/assistant/voice.md 1.2 A.2, 6.3), the web client's `Uplink`: straight to the
 * socket once the extension said `ready`; while a dropped call reconnects the last [HeldFrames] are held and sent first
 * when it is back, so what the user said in the gap is not lost. Audio recorded at a rate `ready` did not ask for is
 * resampled first. Called from the microphone's, the socket's and the page's threads.
 */
internal class VoiceUplink {
    private val held = ArrayDeque<ByteArray>()
    /** The rate the held frames were recorded at. */
    private var heldRate = 0
    private var socket: VoiceSocket? = null
    private var rate = 0

    /** The first [length] bytes of [pcm], recorded at [frameRate] Hz; [pcm] can be reused afterwards. */
    @Synchronized
    fun push(pcm: ByteArray, length: Int, frameRate: Int) {
        val up = socket
        if (up != null) {
            // Another rate: a frame recorded just before the microphone opened again at the new one.
            if (frameRate == rate) up.send(pcm, 0, length)
            else reframePcm(listOf(pcm.copyOf(length)), frameRate, rate).forEach { up.send(it, 0, it.size) }
            return
        }
        if (held.isNotEmpty() && frameRate != heldRate) {
            val again = reframePcm(held.toList(), heldRate, frameRate)
            held.clear()
            held.addAll(again)
        }
        heldRate = frameRate
        held.addLast(pcm.copyOf(length))
        while (held.size > HeldFrames) held.removeFirst()
    }

    /** The extension on [to] is ready for audio at [wanted] Hz: what was held goes first, oldest first. */
    @Synchronized
    fun open(wanted: Int, to: VoiceSocket) {
        rate = wanted
        socket = to
        val frames = if (held.isEmpty()) emptyList() else reframePcm(held.toList(), heldRate, wanted)
        held.clear()
        frames.forEach { to.send(it, 0, it.size) }
    }

    /** The socket went away: hold again until the next [open]. */
    @Synchronized
    fun hold() { socket = null }

    /** The user muted: what is held and not sent yet is silenced too, keeping its length. */
    @Synchronized
    fun silencePending() = held.forEach { it.fill(0) }

    companion object {
        /** 3 seconds of 20 ms frames. */
        const val HeldFrames = 150
    }
}

/**
 * PCM16 little-endian mono [frames] recorded at [from] Hz, again at [to] Hz in 20 ms frames of the same duration
 * (`reframe` in web/src/modules/voice/resample.ts). Going down first runs a windowed-sinc low-pass with its cut-off just
 * under the target's Nyquist, so nothing folds back into the speech; each sample is then read by linear interpolation.
 */
internal fun reframePcm(frames: List<ByteArray>, from: Int, to: Int): List<ByteArray> {
    if (from == to || frames.isEmpty()) return frames
    val input = FloatArray(frames.sumOf { it.size / 2 })
    var at = 0
    for (frame in frames) for (i in 0 until frame.size / 2) {
        input[at++] = ((frame[2 * i + 1].toInt() shl 8) or (frame[2 * i].toInt() and 0xff)) / 32768f
    }
    val taps = if (to < from) lowPassTaps(CutoffShare * to / from, ceil(TapsPerRatio * from / to).toInt() or 1) else null
    // Silence before the first sample and after the last, for the filter and the interpolation to reach into.
    fun sample(i: Int): Double {
        if (taps == null) return if (i in input.indices) input[i].toDouble() else 0.0
        val start = i - taps.size / 2
        var sum = 0.0
        for (k in maxOf(0, -start) until minOf(taps.size, input.size - start)) sum += taps[k] * input[start + k]
        return sum
    }
    val count = (input.size.toLong() * to / from).toInt()
    val out = ByteArray(count * 2)
    for (n in 0 until count) {
        val position = n.toDouble() * from / to
        val i = floor(position).toInt()
        val share = position - i
        val a = sample(i)
        val value = if (share == 0.0) a else a + (sample(i + 1) - a) * share
        val pcm = (value * 32768).roundToInt().coerceIn(Short.MIN_VALUE.toInt(), Short.MAX_VALUE.toInt())
        out[2 * n] = pcm.toByte()
        out[2 * n + 1] = (pcm shr 8).toByte()
    }
    val size = to / 50 * 2
    return (out.indices step size).map { out.copyOfRange(it, minOf(it + size, out.size)) }
}

/** A Blackman-windowed sinc of [count] taps (odd), its cut-off a share of the source rate, its gain at 0 Hz exactly 1. */
private fun lowPassTaps(cutoff: Double, count: Int): DoubleArray {
    val middle = count / 2
    val taps = DoubleArray(count) { i ->
        val x = i - middle
        val sinc = if (x == 0) 2 * cutoff else sin(2 * PI * cutoff * x) / (PI * x)
        sinc * (0.42 - 0.5 * cos(2 * PI * i / (count - 1)) + 0.08 * cos(4 * PI * i / (count - 1)))
    }
    val sum = taps.sum()
    return DoubleArray(count) { taps[it] / sum }
}

/** The low-pass's cut-off as a share of the target rate and its taps per unit of the rate ratio, as the web client's. */
private const val CutoffShare = 0.43
private const val TapsPerRatio = 40.0
