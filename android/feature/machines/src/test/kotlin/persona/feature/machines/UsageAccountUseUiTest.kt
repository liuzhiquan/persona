package persona.feature.machines

import android.content.Context
import androidx.activity.ComponentActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import org.junit.After
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import persona.core.contracts.api.UsageAccount
import persona.core.contracts.api.UsageAccountUse
import persona.core.contracts.api.UsageWindow
import persona.core.designsystem.AppStyle
import persona.core.designsystem.PersonaTheme
import java.time.Instant

/**
 * The current-use status line in the Subscription limits card (#34632): the active / standby / cooling lines render with the
 * right copy, a lone standby account stays quiet, the active+cooling combination is composed, accounts without a `use` stay
 * unchanged, and the lines coexist with the Used/Remaining scale switch. Pure rendering; the mapping itself is covered by
 * [UsageAccountUseTest].
 */
@RunWith(AndroidJUnit4::class)
class UsageAccountUseUiTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private val now = Instant.parse("2026-12-18T09:00:00Z")
    private fun coolingAt(minutes: Long = 40) = now.plusSeconds(minutes * 60).toString()

    private val prefs get() = rule.activity.applicationContext
        .getSharedPreferences("usage_view", Context.MODE_PRIVATE)

    @Before fun clearScale() {
        prefs.edit().remove("percent_scale").apply()
    }

    @After fun clearScaleAfter() {
        prefs.edit().remove("percent_scale").apply()
    }

    private fun account(
        id: String,
        name: String,
        use: UsageAccountUse? = null,
        usedPercent: Double = 42.0,
    ) = UsageAccount(
        id = id,
        provider = "antigravity",
        name = name,
        plan = "Pro",
        sampledAt = now.minusSeconds(30).toString(),
        windows = listOf(UsageWindow("5h", 300, usedPercent)),
        use = use,
    )

    private fun render(accounts: List<UsageAccount>, withScale: Boolean = false) {
        rule.setContent {
            PersonaTheme(darkTheme = false, reduceMotion = true, style = AppStyle.Glass) {
                Box(Modifier.width(360.dp).height(2400.dp).background(PersonaTheme.palette.background)) {
                    if (withScale) {
                        val (scale, setScale) = rememberUsagePercentScale()
                        LazyColumn { usageWindows(accounts, now, scale = scale, onScale = setScale) }
                    } else {
                        LazyColumn { usageWindows(accounts, now) }
                    }
                }
            }
        }
    }

    @Config(sdk = [35], qualifiers = "en-w360dp-h2400dp-xhdpi")
    @Test fun threeAccountsShowActiveStandbyAndCoolingLinesTogether() {
        val accounts = listOf(
            account("agy-active", "Active Account", UsageAccountUse(state = "active", activeOn = listOf("Desk"))),
            account("agy-standby", "Standby Account", UsageAccountUse(state = "standby")),
            account(
                "agy-cooling",
                "Cooling Account",
                UsageAccountUse(state = "cooling", coolingUntil = coolingAt()),
            ),
        )
        render(accounts)

        rule.onNodeWithText("In use on Desk").assertExists()
        rule.onNodeWithText("Standby").assertExists()
        rule.onNodeWithText("Quota used up · Resets in 40m").assertExists()
    }

    @Config(sdk = [35], qualifiers = "en-w360dp-h2400dp-xhdpi")
    @Test fun singleStandbyAccountDoesNotShowStandbyLine() {
        render(listOf(account("agy-solo", "Solo Account", UsageAccountUse(state = "standby"))))

        rule.onNodeWithText("Standby").assertDoesNotExist()
        // The account itself still renders normally.
        rule.onNodeWithText("Solo Account").assertExists()
        rule.onNodeWithText("42%").assertExists()
    }

    @Config(sdk = [35], qualifiers = "en-w360dp-h2400dp-xhdpi")
    @Test fun activeWithCoolingRendersCombinedCopy() {
        val accounts = listOf(
            account(
                "agy-combo",
                "Combo Account",
                UsageAccountUse(state = "active", activeOn = listOf("Desk"), coolingUntil = coolingAt()),
            ),
        )
        render(accounts)

        rule.onNodeWithText("In use on Desk · quota used up · Resets in 40m").assertExists()
        // The plain active wording must not also be present.
        rule.onNodeWithText("In use on Desk").assertDoesNotExist()
    }

    @Config(sdk = [35], qualifiers = "en-w360dp-h2400dp-xhdpi")
    @Test fun accountWithoutUseRendersNoUseLineAndKeepsBars() {
        render(listOf(account("agy-plain", "Plain Account", use = null)))

        rule.onNodeWithText("Plain Account").assertExists()
        rule.onNodeWithText("42%").assertExists()
        rule.onNodeWithText("In use on", substring = true).assertDoesNotExist()
        rule.onNodeWithText("Standby", substring = true).assertDoesNotExist()
        rule.onNodeWithText("Quota used up", substring = true).assertDoesNotExist()
    }

    @Config(sdk = [35], qualifiers = "en-w360dp-h2400dp-xhdpi")
    @Test fun useLinesSurviveTheUsedRemainingScaleSwitch() {
        // Distinct whole percents keep every exact-text query unique on both scales: used 42/20/70 maps to remaining 58/80/30.
        val accounts = listOf(
            account("agy-active", "Active Account", UsageAccountUse(state = "active", activeOn = listOf("Desk")), usedPercent = 42.0),
            account("agy-standby", "Standby Account", UsageAccountUse(state = "standby"), usedPercent = 20.0),
            account(
                "agy-cooling",
                "Cooling Account",
                UsageAccountUse(state = "cooling", coolingUntil = coolingAt()),
                usedPercent = 70.0,
            ),
        )
        render(accounts, withScale = true)

        rule.onNodeWithText("42%").assertExists()
        rule.onNodeWithText("20%").assertExists()
        rule.onNodeWithText("70%").assertExists()
        val remainingLabel = rule.activity.getString(R.string.machines_usage_scale_remaining)
        rule.onNodeWithText(remainingLabel).performClick()
        rule.waitForIdle()

        rule.onNodeWithText("58%").assertExists()
        rule.onNodeWithText("80%").assertExists()
        rule.onNodeWithText("30%").assertExists()
        // The use status lines are independent of the percent scale and remain visible.
        rule.onNodeWithText("In use on Desk").assertExists()
        rule.onNodeWithText("Standby").assertExists()
        rule.onNodeWithText("Quota used up · Resets in 40m").assertExists()
    }
}
