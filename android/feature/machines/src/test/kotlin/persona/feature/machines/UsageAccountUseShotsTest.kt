package persona.feature.machines

import android.graphics.Bitmap
import androidx.activity.ComponentActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import persona.core.contracts.api.UsageAccount
import persona.core.contracts.api.UsageAccountUse
import persona.core.contracts.api.UsageWindow
import persona.core.designsystem.AppStyle
import persona.core.designsystem.PersonaTheme
import java.io.File
import java.time.Instant

/**
 * Parity screenshots for the Antigravity current-use line (#34632): each state (active, standby, cooling) in light and dark,
 * plus a 1.5x large-text pass, written to `build/parity-shots/usage-agy-*.png`. Fixture data only. The PNGs are generated
 * locally by the dev-machine Gradle run and are never committed.
 */
@RunWith(AndroidJUnit4::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class UsageAccountUseShotsTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private fun out(): File = File(System.getProperty("persona.shots") ?: "build/parity-shots").also { it.mkdirs() }
    private val now = Instant.parse("2026-12-18T09:00:00Z")
    private fun coolingAt(minutes: Long = 40) = now.plusSeconds(minutes * 60).toString()

    private fun account(id: String, name: String, use: UsageAccountUse): UsageAccount = UsageAccount(
        id = id,
        provider = "antigravity",
        name = name,
        plan = "Pro",
        sampledAt = now.minusSeconds(30).toString(),
        windows = listOf(UsageWindow("5h", 300, 64.0)),
        use = use,
    )

    /** One focused card per state; standby needs a second use-bearing account so the line is allowed to show. */
    private fun accountsFor(state: String): List<UsageAccount> = when (state) {
        "active" -> listOf(
            account("agy-active", "Antigravity Pro", UsageAccountUse(state = "active", activeOn = listOf("Desk"))),
        )
        "cooling" -> listOf(
            account("agy-cooling", "Antigravity Pro", UsageAccountUse(state = "cooling", coolingUntil = coolingAt())),
        )
        else -> listOf(
            account("agy-standby-a", "Antigravity A", UsageAccountUse(state = "standby")),
            account("agy-standby-b", "Antigravity B", UsageAccountUse(state = "active", activeOn = listOf("Laptop"))),
        )
    }

    private fun expectedText(state: String): String = when (state) {
        "active" -> "In use on Desk"
        "cooling" -> "Quota used up"
        else -> "Standby"
    }

    private fun shoot(state: String, suffix: String, heightDp: Int) {
        val accounts = accountsFor(state)
        var dark by mutableStateOf(false)
        rule.setContent {
            PersonaTheme(darkTheme = dark, reduceMotion = true, style = AppStyle.Glass) {
                Box(
                    Modifier.testTag("shot").width(400.dp).height(heightDp.dp)
                        .background(PersonaTheme.palette.background).padding(horizontal = 16.dp),
                ) {
                    LazyColumn { usageWindows(accounts, now) }
                }
            }
        }
        for (dk in listOf(false, true)) {
            rule.runOnIdle { dark = dk }
            rule.waitForIdle()
            assertTrue(
                "state=$state shows its line",
                rule.onAllNodesWithText(expectedText(state), substring = true).fetchSemanticsNodes().isNotEmpty(),
            )
            val bitmap = rule.onNodeWithTag("shot").captureToImage().asAndroidBitmap()
            val mode = if (dk) "dark" else "light"
            File(out(), "usage-agy-$state-$suffix-$mode.png").outputStream().use {
                bitmap.compress(Bitmap.CompressFormat.PNG, 100, it)
            }
        }
    }

    @Config(sdk = [35], qualifiers = "en-w400dp-h2000dp-xhdpi")
    @Test fun activeLightAndDark() = shoot("active", "normal", 2000)

    @Config(sdk = [35], qualifiers = "en-w400dp-h2000dp-xhdpi")
    @Test fun standbyLightAndDark() = shoot("standby", "normal", 2000)

    @Config(sdk = [35], qualifiers = "en-w400dp-h2000dp-xhdpi")
    @Test fun coolingLightAndDark() = shoot("cooling", "normal", 2000)

    @Config(sdk = [35], qualifiers = "en-w400dp-h2800dp-xhdpi", fontScale = 1.5f)
    @Test fun activeLargeTextOnePointFiveX() = shoot("active", "1.5x", 2800)

    @Config(sdk = [35], qualifiers = "en-w400dp-h2800dp-xhdpi", fontScale = 1.5f)
    @Test fun standbyLargeTextOnePointFiveX() = shoot("standby", "1.5x", 2800)

    @Config(sdk = [35], qualifiers = "en-w400dp-h2800dp-xhdpi", fontScale = 1.5f)
    @Test fun coolingLargeTextOnePointFiveX() = shoot("cooling", "1.5x", 2800)
}
