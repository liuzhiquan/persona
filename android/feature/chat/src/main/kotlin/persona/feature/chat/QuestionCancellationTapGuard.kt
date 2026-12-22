package persona.feature.chat

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.currentStateAsState
import kotlinx.coroutines.delay

/**
 * Holds a question's cancellation control briefly after it is laid out and after the app resumes. A card settling into
 * the footer must not consume a touch aimed at the previous layout and turn it into an answer the owner never chose.
 * Recomposition and a refreshed request with the same id keep the current window. Pointer input only: keyboard and
 * accessibility activation keep their existing direct path, and the control's appearance and enabled state never change.
 */
@Stable
internal class QuestionCancellationTapGuard {
    var placed by mutableStateOf(false)
        private set
    var armed by mutableStateOf(false)
        private set

    fun onPlaced() { placed = true }
    fun updateArmed(value: Boolean) { armed = value }
}

@Composable
internal fun rememberQuestionCancellationTapGuard(requestId: String): QuestionCancellationTapGuard {
    val guard = remember(requestId) { QuestionCancellationTapGuard() }
    val lifecycleState by LocalLifecycleOwner.current.lifecycle.currentStateAsState()
    LaunchedEffect(guard, guard.placed, lifecycleState) {
        guard.updateArmed(false)
        if (guard.placed && lifecycleState.isAtLeast(Lifecycle.State.RESUMED)) {
            delay(QUESTION_CANCELLATION_TAP_GUARD_MS)
            guard.updateArmed(true)
        }
    }
    return guard
}

/** Consume this control's touches at the parent pass while held, before its clickable modifier can accept them. */
internal fun Modifier.questionCancellationTapGuard(guard: QuestionCancellationTapGuard): Modifier =
    onGloballyPositioned { guard.onPlaced() }.pointerInput(guard) {
        awaitPointerEventScope {
            while (true) {
                val event = awaitPointerEvent(PointerEventPass.Initial)
                if (!guard.armed) event.changes.forEach { it.consume() }
            }
        }
    }

private const val QUESTION_CANCELLATION_TAP_GUARD_MS = 450L
