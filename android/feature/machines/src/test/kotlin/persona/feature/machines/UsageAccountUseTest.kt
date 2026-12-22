package persona.feature.machines

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import persona.core.contracts.api.UsageAccountUse
import java.time.Instant
import java.time.ZoneId

/**
 * The current-use line mapping (#34632), aligned with the web's `accountUseLine` in
 * `web/src/lib/usage-popover.ts` and its `usage-popover-use.test.ts`: machine names join, a valid cooling reset rides
 * along, cooling needs a parseable reset, standby appears only with another use-bearing account, and unknown states stay
 * silent. Pure JVM tests; the Compose rendering and text live in [UsageAccountUseUiTest].
 */
class UsageAccountUseTest {

    private val zone = ZoneId.of("UTC")
    private val now = Instant.parse("2026-12-18T09:00:00Z")
    private fun at(minutesFromNow: Long): String = now.plusSeconds(minutesFromNow * 60).toString()

    private fun use(
        state: String,
        activeOn: List<String> = emptyList(),
        coolingUntil: String? = null,
    ) = UsageAccountUse(state = state, activeOn = activeOn, coolingUntil = coolingUntil)

    @Test fun activeNamesTheMachinesJoinedWithComma() {
        val display = accountUseDisplay(use("active", listOf("Desk", "Laptop")), 2, now, zone)
        assertEquals(UsageAccountUseDisplay.Active("Desk, Laptop", null), display)
        assertEquals(UsageAccountUseTone.Active, display?.tone)
    }

    @Test fun activeTrimsAndDropsBlankMachineNames() {
        val display = accountUseDisplay(
            use("active", listOf("  Desk  ", "", "   ", "Laptop")),
            2,
            now,
            zone,
        )
        assertEquals(UsageAccountUseDisplay.Active("Desk, Laptop", null), display)
    }

    @Test fun activeWithCoolingCarriesTheParsedReset() {
        val display = accountUseDisplay(
            use("active", listOf("Desk"), coolingUntil = at(40)),
            1,
            now,
            zone,
        )
        assertEquals(UsageAccountUseDisplay.Active("Desk", ResetIn.Minutes(40)), display)
    }

    @Test fun activeWithUnparseableCoolingStillShowsMachinesWithoutReset() {
        val display = accountUseDisplay(
            use("active", listOf("Desk"), coolingUntil = "not-a-time"),
            1,
            now,
            zone,
        )
        assertEquals(UsageAccountUseDisplay.Active("Desk", null), display)
    }

    @Test fun coolingWithValidResetShowsTheReset() {
        val display = accountUseDisplay(use("cooling", coolingUntil = at(40)), 2, now, zone)
        assertEquals(UsageAccountUseDisplay.Cooling(ResetIn.Minutes(40)), display)
        assertEquals(UsageAccountUseTone.Cooling, display?.tone)
    }

    @Test fun coolingWithoutResetIsSilent() {
        assertNull(accountUseDisplay(use("cooling"), 2, now, zone))
    }

    @Test fun coolingWithEmptyOrIllegalResetIsSilent() {
        assertNull(accountUseDisplay(use("cooling", coolingUntil = ""), 2, now, zone))
        assertNull(accountUseDisplay(use("cooling", coolingUntil = "nonsense"), 2, now, zone))
    }

    @Test fun standbyShowsOnlyWhenAnotherAccountCarriesUse() {
        assertNull(accountUseDisplay(use("standby"), 0, now, zone))
        assertNull(accountUseDisplay(use("standby"), 1, now, zone))
        assertEquals(UsageAccountUseDisplay.Standby, accountUseDisplay(use("standby"), 2, now, zone))
        assertEquals(UsageAccountUseDisplay.Standby, accountUseDisplay(use("standby"), 3, now, zone))
        assertEquals(UsageAccountUseTone.Standby, accountUseDisplay(use("standby"), 2, now, zone)?.tone)
    }

    @Test fun nullUseIsSilent() {
        assertNull(accountUseDisplay(null, 3, now, zone))
    }

    @Test fun activeWithNoMachinesIsSilent() {
        assertNull(accountUseDisplay(use("active"), 3, now, zone))
        assertNull(accountUseDisplay(use("active", listOf("")), 3, now, zone))
        assertNull(accountUseDisplay(use("active", listOf("   ", "\t")), 3, now, zone))
    }

    @Test fun unknownStateIsSilent() {
        assertNull(accountUseDisplay(use("rebalancing", listOf("Desk")), 3, now, zone))
        assertNull(accountUseDisplay(use("", listOf("Desk")), 3, now, zone))
        assertNull(accountUseDisplay(use("some-future-state"), 3, now, zone))
    }

    @Test fun defaultZoneStillResolvesShortResetAsMinutes() {
        // The zone parameter defaults to the system zone; a sub-hour reset is zone-independent.
        val display = accountUseDisplay(use("cooling", coolingUntil = at(20)), 1, now)
        assertEquals(UsageAccountUseDisplay.Cooling(ResetIn.Minutes(20)), display)
    }
}
