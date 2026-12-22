package persona.core.contracts

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Test
import persona.core.contracts.api.UsageAccount
import persona.core.contracts.api.UsageAccountUse
import persona.core.contracts.api.UsageWindow
import persona.core.contracts.api.UsageWindows

class UsageAccountContractTest {
    @Test fun decodesOptionalAccountLabelAndIgnoresUnknownFields() {
        val raw = """
            {
              "accounts": [
                {
                  "id": "agy-1",
                  "provider": "agy",
                  "name": "Google AI Ultra",
                  "plan": "Google AI Ultra",
                  "account_label": "alex@example.com",
                  "sampled_at": "2026-11-23T04:00:00Z",
                  "local": true,
                  "machines": ["MacBook"],
                  "reading_source": "rollout",
                  "has_account_details": true,
                  "future_field": {"enabled": true},
                  "windows": [{"label": "5h", "window_minutes": 300, "used_percent": 25.0}]
                },
                {
                  "id": "codex-legacy",
                  "provider": "codex",
                  "name": "Codex Pro",
                  "plan": "pro",
                  "sampled_at": "2026-11-23T04:00:00Z",
                  "windows": [{"label": "7d", "window_minutes": 10080, "used_percent": 40.0}]
                },
                {
                  "id": "claude-null",
                  "provider": "claude",
                  "name": "Claude Max",
                  "plan": "max",
                  "account_label": null,
                  "sampled_at": "2026-11-23T04:00:00Z",
                  "windows": [{"label": "5h", "window_minutes": 300, "used_percent": 15.0}]
                }
              ],
              "checked_at": "2026-11-23T04:01:00Z"
            }
        """.trimIndent()

        val decoded = JsonCodec.decodeFromString<UsageWindows>(raw)
        assertEquals(3, decoded.accounts.size)

        val agy = decoded.accounts[0]
        assertEquals("agy-1", agy.id)
        assertEquals("agy", agy.provider)
        assertEquals("Google AI Ultra", agy.name)
        assertEquals("Google AI Ultra", agy.plan)
        assertEquals("alex@example.com", agy.accountLabel)

        val legacy = decoded.accounts[1]
        assertEquals("codex-legacy", legacy.id)
        assertEquals("Codex Pro", legacy.name)
        assertNull(legacy.accountLabel)

        val nullLabel = decoded.accounts[2]
        assertEquals("claude-null", nullLabel.id)
        assertNull(nullLabel.accountLabel)
    }

    @Test fun roundTripsAccountLabelWithoutAlteringIdentity() {
        val original = UsageAccount(
            id = "codex-work",
            provider = "codex",
            name = "Codex Plus",
            plan = "plus",
            windows = listOf(UsageWindow("5h", 300, 12.5)),
            sampledAt = "2026-11-23T04:00:00Z",
            accountLabel = "Work Codex",
        )
        val json = JsonCodec.encodeToString(UsageAccount.serializer(), original)
        val roundTripped = JsonCodec.decodeFromString(UsageAccount.serializer(), json)
        assertEquals(original, roundTripped)
        assertEquals("codex-work", roundTripped.id)
        assertEquals("Work Codex", roundTripped.accountLabel)
    }

    @Test fun decodesAccountUseForActiveStandbyAndCooling() {
        val raw = """
            {
              "accounts": [
                {
                  "id": "agy-active",
                  "provider": "antigravity",
                  "use": {"state": "active", "active_on": ["Desk", "Laptop"], "cooling_until": "2026-12-18T10:00:00Z"}
                },
                {
                  "id": "agy-standby",
                  "provider": "antigravity",
                  "use": {"state": "standby"}
                },
                {
                  "id": "agy-cooling",
                  "provider": "antigravity",
                  "use": {"state": "cooling", "cooling_until": "2026-12-18T11:00:00Z"}
                }
              ]
            }
        """.trimIndent()

        val decoded = JsonCodec.decodeFromString<UsageWindows>(raw)
        assertEquals(3, decoded.accounts.size)

        val active = decoded.accounts[0].use
        assertNotNull(active)
        assertEquals("active", active!!.state)
        assertEquals(listOf("Desk", "Laptop"), active.activeOn)
        assertEquals("2026-12-18T10:00:00Z", active.coolingUntil)

        val standby = decoded.accounts[1].use
        assertNotNull(standby)
        assertEquals("standby", standby!!.state)
        assertEquals(emptyList<String>(), standby.activeOn)
        assertNull(standby.coolingUntil)

        val cooling = decoded.accounts[2].use
        assertNotNull(cooling)
        assertEquals("cooling", cooling!!.state)
        assertEquals(emptyList<String>(), cooling.activeOn)
        assertEquals("2026-12-18T11:00:00Z", cooling.coolingUntil)
    }

    @Test fun missingUseDecodesToNullForOlderHubWithoutRegression() {
        val raw = """
            {
              "accounts": [
                {
                  "id": "agy-legacy",
                  "provider": "agy",
                  "name": "Antigravity",
                  "sampled_at": "2026-11-23T04:00:00Z",
                  "windows": [{"label": "5h", "window_minutes": 300, "used_percent": 25.0}]
                }
              ]
            }
        """.trimIndent()

        val decoded = JsonCodec.decodeFromString<UsageWindows>(raw)
        val account = decoded.accounts.single()
        assertEquals("agy-legacy", account.id)
        assertEquals("agy", account.provider)
        assertEquals(1, account.windows.size)
        assertNull(account.use)
    }

    @Test fun unknownUseStateAndExtraFutureFieldsAreTolerated() {
        val raw = """
            {
              "accounts": [
                {
                  "id": "agy-future",
                  "provider": "antigravity",
                  "future_account_field": true,
                  "use": {
                    "state": "rebalancing",
                    "active_on": ["Desk"],
                    "cooling_until": null,
                    "future_use_metric": 42,
                    "future_nested": {"enabled": true}
                  }
                }
              ]
            }
        """.trimIndent()

        val decoded = JsonCodec.decodeFromString<UsageWindows>(raw)
        val use = decoded.accounts.single().use
        assertNotNull(use)
        assertEquals("rebalancing", use!!.state)
        assertEquals(listOf("Desk"), use.activeOn)
        assertNull(use.coolingUntil)
    }

    @Test fun roundTripsAccountUseWithAllFields() {
        val original = UsageAccount(
            id = "agy-1",
            provider = "antigravity",
            use = UsageAccountUse(
                state = "active",
                activeOn = listOf("Desk"),
                coolingUntil = "2026-12-18T10:00:00Z",
            ),
        )
        val json = JsonCodec.encodeToString(UsageAccount.serializer(), original)
        val roundTripped = JsonCodec.decodeFromString(UsageAccount.serializer(), json)
        assertEquals(original, roundTripped)
        assertEquals("Desk", roundTripped.use?.activeOn?.single())
    }
}
