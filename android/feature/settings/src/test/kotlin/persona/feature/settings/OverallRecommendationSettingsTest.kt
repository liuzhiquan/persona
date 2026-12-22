package persona.feature.settings

import android.app.Application
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.state.ToggleableState
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import kotlinx.coroutines.flow.MutableStateFlow
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import persona.core.contracts.UIPlacementAccess
import persona.core.contracts.UIPlacementEdit
import persona.core.contracts.UIPlacementEditResult
import persona.core.contracts.UIPlacementEditor
import persona.core.contracts.UIPlacementEditorState
import persona.core.contracts.UIPlacementSnapshot
import persona.core.contracts.generated.UIPlacementAdoptRecommendation
import persona.core.contracts.generated.UIPlacementBinding
import persona.core.contracts.generated.UIPlacementBucket
import persona.core.contracts.generated.UIPlacementClearOverride
import persona.core.contracts.generated.UIPlacementEntry
import persona.core.contracts.generated.UIPlacementID
import persona.core.contracts.generated.UIPlacementLayout
import persona.core.contracts.generated.UIPlacementManagerID
import persona.core.contracts.generated.UIPlacementOwnerKind
import persona.core.contracts.generated.UIPlacementOwnerRef
import persona.core.contracts.generated.UIPlacementPatch
import persona.core.contracts.generated.UIPlacementRecommendation
import persona.core.contracts.generated.UIPlacementRegionID
import persona.core.contracts.generated.UIPlacementRevision
import persona.core.contracts.generated.UIPlacementScope
import persona.core.contracts.generated.UIPlacementVisibility
import persona.core.designsystem.PersonaTheme

@RunWith(AndroidJUnit4::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = "en-w360dp-h960dp-xhdpi")
class OverallRecommendationSettingsTest {
    @get:Rule val rule = createComposeRule()

    private val owner = UIPlacementOwnerRef(
        UIPlacementOwnerKind.HubPublic, "hub", UIPlacementManagerID("layout-owner"),
    )
    private val global = UIPlacementScope("global")
    private val client = UIPlacementScope("android:compact")
    private val region = UIPlacementRegionID("core/conversation.header")
    private val overridden = UIPlacementID("core/conversation.files")
    private val safe = UIPlacementID("core/conversation.new-chat")

    private fun entry(id: UIPlacementID, visibility: UIPlacementVisibility) = UIPlacementEntry(
        id = id,
        binding = UIPlacementBinding(hosts = listOf("android")),
        visibility = visibility,
    )

    private fun snapshot(digest: String = "digest-1"): UIPlacementSnapshot {
        val baseline = listOf(
            UIPlacementBucket(
                scope = global, regionId = region,
                entries = listOf(
                    entry(overridden, UIPlacementVisibility.Pinned),
                    entry(safe, UIPlacementVisibility.Pinned),
                ),
            ),
        )
        return UIPlacementSnapshot(
            layout = UIPlacementLayout(
                owner = owner,
                revision = UIPlacementRevision("rev-1"),
                baseline = baseline,
                overrides = listOf(
                    UIPlacementBucket(
                        scope = client, regionId = region,
                        entries = listOf(entry(overridden, UIPlacementVisibility.Pinned)),
                    ),
                ),
            ),
            recommendation = UIPlacementRecommendation(
                digest = digest,
                baseline = listOf(
                    UIPlacementBucket(
                        scope = global, regionId = region,
                        entries = listOf(
                            entry(overridden, UIPlacementVisibility.Hidden),
                            entry(safe, UIPlacementVisibility.More),
                        ),
                    ),
                ),
            ),
        )
    }

    private class FakeEditor(
        snapshot: UIPlacementSnapshot,
        access: UIPlacementAccess = UIPlacementAccess.Ready,
    ) : UIPlacementEditor {
        override val state = MutableStateFlow(UIPlacementEditorState(snapshot, access))
        val patches = mutableListOf<UIPlacementPatch>()

        override fun refresh() = Unit

        override suspend fun edit(preview: UIPlacementSnapshot, change: UIPlacementEdit): UIPlacementEditResult {
            patches += change.patch(preview)
            return UIPlacementEditResult.Saved
        }

        fun emit(snapshot: UIPlacementSnapshot) {
            state.value = UIPlacementEditorState(snapshot, UIPlacementAccess.Ready)
        }
    }

    @Before fun clearDismissals() {
        ApplicationProvider.getApplicationContext<Application>()
            .getSharedPreferences("layout-recommendation-updates", 0)
            .edit().clear().commit()
    }

    private fun render(editor: UIPlacementEditor) {
        rule.setContent {
            PersonaTheme(reduceMotion = true) {
                InterfaceLayoutSettingsPage(editor, "Assistant", null, emptyList(), {}, {})
            }
        }
    }

    private fun changeKey(id: UIPlacementID, leaf: String = "visibility") =
        "${region.raw}:${id.raw}:$leaf"

    private fun assertCheckbox(tag: String, state: ToggleableState) {
        rule.onNodeWithTag(tag, useUnmergedTree = true).assert(
            SemanticsMatcher.expectValue(SemanticsProperties.ToggleableState, state),
        )
    }

    @Test fun legacyHubWithoutDigestHidesTheRow() {
        val legacy = FakeEditor(snapshot(digest = ""))
        render(legacy)
        rule.onNodeWithText("Recommended layout updates").assertDoesNotExist()
    }

    @Test fun readOnlyHubHidesTheRowAndNeverWrites() {
        val readOnly = FakeEditor(snapshot(), UIPlacementAccess.ReadOnly)
        render(readOnly)
        rule.onNodeWithText("Recommended layout updates").assertDoesNotExist()
        assertEquals(0, readOnly.patches.size)
    }

    @Test fun previewPreselectsSafeUpdatesAndAppliesOneAdoptionWithoutOverrideClears() {
        val editor = FakeEditor(snapshot())
        render(editor)

        rule.onNodeWithText("Recommended layout updates").performClick()
        rule.onNodeWithText("Review layout updates").assertExists()
        rule.onNodeWithText("Replaces your custom setting", substring = true).assertExists()
        assertCheckbox("overall-change-${changeKey(safe)}", ToggleableState.On)
        assertCheckbox("overall-change-${changeKey(overridden)}", ToggleableState.Off)

        rule.onNodeWithText("Apply selected").performClick()
        rule.waitForIdle()

        val patch = editor.patches.single()
        assertNull(patch.presetId)
        val adoption = patch.operations.single() as UIPlacementAdoptRecommendation
        assertEquals(listOf(safe), adoption.confirmed.map { it.target.id })
    }

    @Test fun optingIntoAnOverrideAppendsClearOverrideInTheSameAtomicPatch() {
        val editor = FakeEditor(snapshot())
        render(editor)

        rule.onNodeWithText("Recommended layout updates").performClick()
        rule.onNodeWithTag("overall-change-row-${changeKey(overridden)}").performClick()
        rule.onNodeWithText("Apply selected").performClick()
        rule.waitForIdle()

        val patch = editor.patches.single()
        assertEquals(2, patch.operations.size)
        val adoption = patch.operations.first() as UIPlacementAdoptRecommendation
        assertEquals(setOf(safe, overridden), adoption.confirmed.map { it.target.id }.toSet())
        val clear = patch.operations[1] as UIPlacementClearOverride
        assertEquals(overridden, clear.target.id)
        assertEquals(client, clear.target.scope)
    }

    @Test fun ignoringSuppressesOnlyTheCurrentDigestAndNewRecommendationsResurface() {
        val editor = FakeEditor(snapshot())
        render(editor)

        rule.onNodeWithContentDescription("Ignore this recommendation version").performClick()
        rule.waitForIdle()
        rule.onNodeWithText("Recommended layout updates").assertDoesNotExist()

        editor.emit(snapshot(digest = "digest-2"))
        rule.waitForIdle()
        rule.onNodeWithText("Recommended layout updates").assertExists()
    }
}
