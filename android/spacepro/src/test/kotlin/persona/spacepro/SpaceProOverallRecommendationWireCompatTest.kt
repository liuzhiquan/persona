package persona.spacepro

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import persona.core.contracts.JsonCodec
import persona.core.contracts.UIPlacementAccess
import persona.core.contracts.UIPlacementEditorState
import persona.core.contracts.UIPlacementSnapshot
import persona.core.contracts.buildOverallLayoutAdoptionEdit
import persona.core.contracts.generated.UIPlacementAdoptRecommendation
import persona.core.contracts.generated.UIPlacementClearOverride
import persona.core.contracts.generated.UIPlacementScope
import persona.core.contracts.planOverallLayoutAdoption

/**
 * Space Pro has no overall-placement editor. These tests keep its old/new Hub decoding and write boundary pinned:
 * planning never turns a read-only or legacy session into a write, and every generated target stays in the requested
 * Android client scope. Native spatial catalog and host-tool boundaries remain covered by
 * [SpaceProCompactFocusWireCompatTest].
 */
class SpaceProOverallRecommendationWireCompatTest {
    private val androidCompact = UIPlacementScope("android:compact")
    private val ownerJson = """{"kind":"hub_public","hub_scope":"hub","manager_id":"layout-owner"}"""

    private fun decode(json: String): UIPlacementSnapshot =
        JsonCodec.decodeFromString<UIPlacementSnapshot>(json)

    @Test fun legacyHubWithoutDigestOrWritableAccessNeverBuildsABatch() {
        val snapshot = decode(
            """
            {
              "layout": {"owner": $ownerJson, "revision": "old-rev", "baseline": [], "overrides": []},
              "recommendation": {"digest": ""},
              "protected_undo": {"revision": "old-rev", "scopes": ["global"]}
            }
            """.trimIndent(),
        )

        val plan = planOverallLayoutAdoption(snapshot, androidCompact)
        assertFalse(plan.available)
        assertTrue(plan.changes.isEmpty())
        assertNull(buildOverallLayoutAdoptionEdit(plan, setOf("any-change")))

        val readOnly = UIPlacementEditorState(snapshot, UIPlacementAccess.ReadOnly)
        assertEquals(UIPlacementAccess.ReadOnly, readOnly.access)
        assertFalse(readOnly.access == UIPlacementAccess.Ready)
        assertEquals(snapshot, readOnly.snapshot)
    }

    @Test fun newHubPlansAndroidDiffsWithoutTouchingGlobalOrWebOnlyRegions() {
        val snapshot = decode(
            """
            {
              "layout": {
                "owner": $ownerJson,
                "revision": "rev-8",
                "baseline": [
                  {"scope":"global","region_id":"core/conversation.header","entries":[
                    {"id":"core/conversation.files","visibility":"pinned","binding":{"hosts":["android"]}},
                    {"id":"core/conversation.new-chat","visibility":"pinned","binding":{"hosts":["android"]}}
                  ]}
                ],
                "overrides": [
                  {"scope":"android:compact","region_id":"core/conversation.header","entries":[
                    {"id":"core/conversation.files","visibility":"pinned"}
                  ]}
                ]
              },
              "recommendation": {
                "digest": "digest-8",
                "baseline": [
                  {"scope":"global","region_id":"core/conversation.header","entries":[
                    {"id":"core/conversation.files","visibility":"hidden","binding":{"hosts":["android"]}},
                    {"id":"core/conversation.new-chat","visibility":"more","binding":{"hosts":["android"]}}
                  ]},
                  {"scope":"global","region_id":"core/web.sidebar","limit":9,"entries":[
                    {"id":"web/item","visibility":"pinned","binding":{"hosts":["web"]}}
                  ]}
                ]
              },
              "protected_undo": {"revision":"rev-8","scopes":["android:compact"]}
            }
            """.trimIndent(),
        )

        val plan = planOverallLayoutAdoption(snapshot, androidCompact)
        assertTrue(plan.available)
        assertEquals(2, plan.totalCount)
        assertEquals(1, plan.overrideCount)
        assertEquals(listOf("core/conversation.header"), plan.regions.map { it.regionId.raw })

        val readOnly = UIPlacementEditorState(snapshot, UIPlacementAccess.ReadOnly)
        assertFalse(readOnly.access == UIPlacementAccess.Ready)

        val edit = requireNotNull(buildOverallLayoutAdoptionEdit(plan, plan.changes.mapTo(hashSetOf()) { it.key }))
        val patch = edit.patch(snapshot)
        assertNull(patch.presetId)
        assertEquals("rev-8", patch.revision.raw)

        val adoption = patch.operations.single { it is UIPlacementAdoptRecommendation } as UIPlacementAdoptRecommendation
        assertEquals("digest-8", adoption.recommendationDigest)
        assertEquals(2, adoption.confirmed.size)
        assertTrue(adoption.confirmed.all { it.target.scope == androidCompact })
        assertTrue(adoption.confirmed.all { it.target.regionId.raw == "core/conversation.header" })

        val clears = patch.operations.filterIsInstance<UIPlacementClearOverride>()
        assertEquals(1, clears.size)
        assertTrue(clears.all { it.target.scope == androidCompact })
        assertEquals("core/conversation.files", clears.single().target.id?.raw)
    }
}
