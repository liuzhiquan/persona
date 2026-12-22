package persona.core.contracts

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import persona.core.contracts.generated.UIPlacementAdoptRecommendation
import persona.core.contracts.generated.UIPlacementBinding
import persona.core.contracts.generated.UIPlacementBucket
import persona.core.contracts.generated.UIPlacementClearOverride
import persona.core.contracts.generated.UIPlacementConfirmation
import persona.core.contracts.generated.UIPlacementEntry
import persona.core.contracts.generated.UIPlacementEntryChoices
import persona.core.contracts.generated.UIPlacementEntryVariantID
import persona.core.contracts.generated.UIPlacementID
import persona.core.contracts.generated.UIPlacementIndent
import persona.core.contracts.generated.UIPlacementIndentAnchor
import persona.core.contracts.generated.UIPlacementIndentChoices
import persona.core.contracts.generated.UIPlacementLayout
import persona.core.contracts.generated.UIPlacementLeaf
import persona.core.contracts.generated.UIPlacementManagerID
import persona.core.contracts.generated.UIPlacementOwnerKind
import persona.core.contracts.generated.UIPlacementOwnerRef
import persona.core.contracts.generated.UIPlacementPatch
import persona.core.contracts.generated.UIPlacementRecommendation
import persona.core.contracts.generated.UIPlacementRegionID
import persona.core.contracts.generated.UIPlacementRevision
import persona.core.contracts.generated.UIPlacementScope
import persona.core.contracts.generated.UIPlacementSlotID
import persona.core.contracts.generated.UIPlacementTarget
import persona.core.contracts.generated.UIPlacementVariantID
import persona.core.contracts.generated.UIPlacementVisibility

class UIPlacementOverallRecommendationPlanTest {
    private val owner = UIPlacementOwnerRef(
        UIPlacementOwnerKind.HubPublic, "test-hub", UIPlacementManagerID("layout-owner"),
    )
    private val global = UIPlacementScope("global")
    private val form = UIPlacementScope("compact")
    private val client = UIPlacementScope("android:compact")
    private val regularForm = UIPlacementScope("regular")
    private val regularClient = UIPlacementScope("android:regular")

    private val headerRegion = UIPlacementRegionID("core/conversation.header")
    private val composerRegion = UIPlacementRegionID("core/composer.actions")
    private val processRegion = UIPlacementRegionID("core/message.process-blocks")
    private val webRegion = UIPlacementRegionID("core/web.sidebar")

    private val first = UIPlacementID("core/conversation.first")
    private val second = UIPlacementID("core/conversation.second")
    private val slotted = UIPlacementID("core/conversation.slotted")
    private val varianted = UIPlacementID("core/conversation.variant")
    private val fresh = UIPlacementID("core/conversation.fresh")
    private val composerAction = UIPlacementID("core/composer.model")
    private val backgroundActivity = UIPlacementID("core/message.background-activity")

    private fun entry(
        id: UIPlacementID,
        visibility: UIPlacementVisibility = UIPlacementVisibility.Pinned,
        hosts: List<String> = listOf("android"),
        slot: UIPlacementSlotID? = null,
        variant: UIPlacementEntryVariantID? = null,
    ) = UIPlacementEntry(
        id = id,
        binding = UIPlacementBinding(hosts = hosts),
        visibility = visibility,
        slot = slot,
        variant = variant,
    )

    private fun bucket(
        scope: UIPlacementScope,
        region: UIPlacementRegionID,
        entries: List<UIPlacementEntry>? = null,
        order: List<UIPlacementID>? = null,
        limit: Int? = null,
        variant: UIPlacementVariantID? = null,
        indent: UIPlacementIndent? = null,
    ) = UIPlacementBucket(
        scope = scope,
        regionId = region,
        entries = entries,
        order = order,
        limit = limit,
        variant = variant,
        indent = indent,
    )

    private fun snapshot(
        recommendation: List<UIPlacementBucket>,
        baseline: List<UIPlacementBucket> = recommendation,
        overrides: List<UIPlacementBucket> = emptyList(),
        entryChoices: List<UIPlacementEntryChoices> = emptyList(),
        indentChoices: List<UIPlacementIndentChoices> = emptyList(),
        digest: String = "digest-1",
        entryPresentation: Boolean = true,
    ) = UIPlacementSnapshot(
        layout = UIPlacementLayout(owner, UIPlacementRevision("rev-1"), baseline, overrides),
        recommendation = UIPlacementRecommendation(
            digest = digest,
            baseline = recommendation,
            entryChoices = entryChoices,
            indentChoices = indentChoices,
        ),
        entryPresentation = entryPresentation,
    )

    private fun headerIndentChoice() = UIPlacementIndentChoices(
        scope = client,
        regionId = headerRegion,
        minHeadingUnits = 0,
        maxHeadingUnits = 4,
        defaultHeadingUnits = 1,
        minRowUnits = 0,
        maxRowUnits = 4,
        defaultRowUnits = 1,
        anchors = UIPlacementIndentAnchor.ALL,
        defaultAnchor = UIPlacementIndentAnchor.Disclosure,
    )

    private fun backgroundSnapshot(
        overrides: List<UIPlacementBucket> = emptyList(),
        baselineVisibility: UIPlacementVisibility = UIPlacementVisibility.Pinned,
    ) = snapshot(
        recommendation = listOf(
            bucket(
                global, processRegion,
                entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Hidden)),
            ),
        ),
        baseline = listOf(
            bucket(
                global, processRegion,
                entries = listOf(entry(backgroundActivity, baselineVisibility)),
            ),
        ),
        overrides = overrides,
    )

    @Test fun aggregatesEveryApplicableLeafAndMarksOnlyExactScopeOverrides() {
        val recHeader = bucket(
            global, headerRegion,
            entries = listOf(
                entry(first, UIPlacementVisibility.Hidden),
                entry(second, UIPlacementVisibility.More),
                entry(slotted, slot = UIPlacementSlotID("toolbar")),
                entry(varianted, variant = UIPlacementEntryVariantID("label")),
            ),
            limit = 4,
            variant = UIPlacementVariantID("comfortable"),
            indent = UIPlacementIndent(2, 1, UIPlacementIndentAnchor.Dot),
        )
        val recComposer = bucket(
            global, composerRegion,
            entries = listOf(entry(composerAction, UIPlacementVisibility.Hidden)),
            limit = 3,
        )
        val recWeb = bucket(
            global, webRegion,
            entries = listOf(entry(UIPlacementID("web/item"), hosts = listOf("web"))),
            limit = 9,
        )
        val baselineHeader = bucket(
            global, headerRegion,
            entries = listOf(
                entry(first), entry(second), entry(slotted), entry(varianted),
            ),
            limit = 6,
            variant = UIPlacementVariantID("compact"),
        )
        val exactOverrides = listOf(
            bucket(
                client, headerRegion,
                entries = listOf(entry(first)),
                limit = 7,
                variant = UIPlacementVariantID("compact"),
                indent = UIPlacementIndent(headingUnits = 3),
            ),
        )
        val snapshot = snapshot(
            recommendation = listOf(recHeader, recComposer, recWeb),
            baseline = listOf(
                baselineHeader,
                bucket(global, composerRegion, entries = listOf(entry(composerAction))),
            ),
            overrides = exactOverrides,
            entryChoices = listOf(
                UIPlacementEntryChoices(
                    client, headerRegion, slotted,
                    slots = listOf(UIPlacementSlotID("toolbar")),
                ),
                UIPlacementEntryChoices(
                    client, headerRegion, varianted,
                    variants = listOf(UIPlacementEntryVariantID("label")),
                ),
            ),
            indentChoices = listOf(headerIndentChoice()),
        )

        val plan = planOverallLayoutAdoption(snapshot, client)

        assertTrue(plan.available)
        assertEquals(9, plan.totalCount)
        assertEquals(5, plan.safeCount)
        assertEquals(4, plan.overrideCount)
        assertEquals(setOf(headerRegion, composerRegion), plan.regions.map { it.regionId }.toSet())
        assertTrue(plan.changes.none { it.regionId == webRegion })
        assertTrue(plan.changes.all { it.targetScope == client })

        val byLeaf = plan.changes.associateBy { it.key }
        val firstChange = byLeaf.getValue(changeKey(headerRegion, first, UIPlacementLeaf.Visibility))
        assertTrue(firstChange.overwritesUserOverride)
        assertFalse(firstChange.defaultSelected)
        val secondChange = byLeaf.getValue(changeKey(headerRegion, second, UIPlacementLeaf.Visibility))
        assertFalse(secondChange.overwritesUserOverride)
        assertTrue(secondChange.defaultSelected)
        assertTrue(byLeaf.containsKey(changeKey(headerRegion, slotted, UIPlacementLeaf.Slot)))
        assertTrue(byLeaf.containsKey(changeKey(headerRegion, varianted, UIPlacementLeaf.EntryVariant)))
        assertTrue(byLeaf.containsKey(changeKey(headerRegion, null, UIPlacementLeaf.Limit)))
        assertTrue(byLeaf.containsKey(changeKey(headerRegion, null, UIPlacementLeaf.Variant)))
        assertTrue(byLeaf.containsKey(changeKey(headerRegion, null, UIPlacementLeaf.Indent)))
        assertTrue(byLeaf.containsKey(changeKey(composerRegion, null, UIPlacementLeaf.Limit)))

        val defaultKeys = plan.changes.filter { it.defaultSelected }.mapTo(hashSetOf()) { it.key }
        val defaultEdit = buildOverallLayoutAdoptionEdit(plan, defaultKeys)
        assertNotNull(defaultEdit)
        val defaultPatch = defaultEdit!!.patch(snapshot)
        val defaultAdoption = defaultPatch.operations.single() as UIPlacementAdoptRecommendation
        assertEquals(5, defaultAdoption.confirmed.size)
        assertEquals("rev-1", defaultAdoption.revision.raw)
        assertEquals("digest-1", defaultAdoption.recommendationDigest)
        assertNull(defaultPatch.presetId)

        val allKeys = plan.changes.mapTo(hashSetOf()) { it.key }
        val edit = buildOverallLayoutAdoptionEdit(plan, allKeys)
        assertNotNull(edit)
        val patch = edit!!.patch(snapshot)
        assertEquals(1 + 4, patch.operations.size)
        val adoption = patch.operations.first() as UIPlacementAdoptRecommendation
        assertEquals(9, adoption.confirmed.size)
        val clears = patch.operations.drop(1).filterIsInstance<UIPlacementClearOverride>()
        assertEquals(4, clears.size)
        assertEquals(
            setOf(
                UIPlacementLeaf.Visibility, UIPlacementLeaf.Limit,
                UIPlacementLeaf.Variant, UIPlacementLeaf.Indent,
            ),
            clears.map { it.leaf }.toSet(),
        )
        assertTrue(clears.all { it.target.scope == client })
    }

    @Test fun unadoptedEntryConfirmsBindingAndOfferedPresentationLeavesTogether() {
        val recommendation = listOf(
            bucket(
                global, headerRegion,
                entries = listOf(
                    entry(
                        fresh, UIPlacementVisibility.Pinned,
                        slot = UIPlacementSlotID("row"),
                        variant = UIPlacementEntryVariantID("strong"),
                    ),
                ),
            ),
        )
        val snapshot = snapshot(
            recommendation = recommendation,
            baseline = emptyList(),
            entryChoices = listOf(
                UIPlacementEntryChoices(
                    client, headerRegion, fresh,
                    slots = listOf(UIPlacementSlotID("row")),
                    variants = listOf(UIPlacementEntryVariantID("strong")),
                ),
            ),
        )

        val plan = planOverallLayoutAdoption(snapshot, client)

        val change = plan.changes.single()
        assertEquals(UIPlacementLeaf.Binding, change.leaf)
        assertEquals(3, change.confirmations.size)
        assertEquals(
            listOf(
                UIPlacementLeaf.Binding, UIPlacementLeaf.Slot, UIPlacementLeaf.EntryVariant,
            ),
            change.confirmations.map { it.leaf },
        )
        assertFalse(change.overwritesUserOverride)
        val patch = buildOverallLayoutAdoptionEdit(plan, setOf(change.key))!!.patch(snapshot)
        assertEquals(1, patch.operations.size)
        assertEquals(3, (patch.operations.single() as UIPlacementAdoptRecommendation).confirmed.size)
    }

    @Test fun presentationLeavesAreNotOfferedWithoutTheNegotiatedEntryView() {
        val recommendation = listOf(
            bucket(
                global, headerRegion,
                entries = listOf(
                    entry(
                        fresh, UIPlacementVisibility.Pinned,
                        slot = UIPlacementSlotID("row"),
                        variant = UIPlacementEntryVariantID("strong"),
                    ),
                ),
            ),
        )
        val snapshot = snapshot(
            recommendation = recommendation,
            baseline = emptyList(),
            entryChoices = listOf(
                UIPlacementEntryChoices(
                    client, headerRegion, fresh,
                    slots = listOf(UIPlacementSlotID("row")),
                    variants = listOf(UIPlacementEntryVariantID("strong")),
                ),
            ),
            entryPresentation = false,
        )

        val change = planOverallLayoutAdoption(snapshot, client).changes.single()
        assertEquals(
            listOf(UIPlacementLeaf.Binding),
            change.confirmations.map { it.leaf },
        )
    }

    @Test fun ancestorOverridesMaskLeavesAndAreNotMarkedAsExactScopeOverwrites() {
        val recommendation = listOf(
            bucket(
                global, headerRegion,
                entries = listOf(entry(first, UIPlacementVisibility.Pinned)),
                limit = 4,
                variant = UIPlacementVariantID("comfortable"),
            ),
        )
        val snapshot = snapshot(
            recommendation = recommendation,
            baseline = listOf(
                bucket(global, headerRegion, entries = listOf(entry(first)), limit = 6),
            ),
            overrides = listOf(
                bucket(
                    form, headerRegion,
                    entries = listOf(entry(first, UIPlacementVisibility.Hidden)),
                    limit = 9,
                    variant = UIPlacementVariantID("fixed"),
                ),
            ),
        )

        val plan = planOverallLayoutAdoption(snapshot, client)

        assertTrue(plan.available)
        assertTrue(plan.changes.isEmpty())
    }

    @Test fun orderDiffUsesServerRecommendedOrderAndMarksExactOrderOverride() {
        val ids = listOf(first, second, slotted)
        val recommendation = listOf(
            bucket(global, headerRegion, entries = ids.map { entry(it) }),
        )
        val snapshot = snapshot(
            recommendation = recommendation,
            baseline = listOf(bucket(global, headerRegion, entries = ids.map { entry(it) })),
            overrides = listOf(bucket(client, headerRegion, order = listOf(slotted, first, second))),
        )

        val plan = planOverallLayoutAdoption(snapshot, client)

        val orderChanges = plan.changes.filter { it.leaf == UIPlacementLeaf.Order }
        assertEquals(listOf(slotted), orderChanges.map { it.entryId })
        assertTrue(orderChanges.single().overwritesUserOverride)
        val patch = buildOverallLayoutAdoptionEdit(
            plan, orderChanges.mapTo(hashSetOf()) { it.key },
        )!!.patch(snapshot)
        val adoption = patch.operations.first() as UIPlacementAdoptRecommendation
        assertEquals(listOf(slotted), adoption.confirmed.map { it.target.id })
        assertEquals(UIPlacementLeaf.Order, adoption.confirmed.single().leaf)
        assertEquals(UIPlacementLeaf.Order, (patch.operations[1] as UIPlacementClearOverride).leaf)
    }

    @Test fun backgroundActivityAdoptsAtGlobalForEitherAndroidFormFactor() {
        val snapshot = backgroundSnapshot()

        for (scope in listOf(client, regularClient)) {
            val plan = planOverallLayoutAdoption(snapshot, scope)
            val change = plan.changes.single()
            assertEquals(backgroundActivity, change.entryId)
            assertEquals(UIPlacementLeaf.Visibility, change.leaf)
            assertEquals(global, change.target.scope)
            assertFalse(change.overwritesUserOverride)
            assertTrue(change.defaultSelected)

            val patch = buildOverallLayoutAdoptionEdit(plan, setOf(change.key))!!.patch(snapshot)
            val adoption = patch.operations.single() as UIPlacementAdoptRecommendation
            assertEquals(listOf(global), adoption.confirmed.map { it.target.scope })
            assertEquals(backgroundActivity, adoption.confirmed.single().target.id)
        }
    }

    @Test fun backgroundActivityGlobalOverrideIsAnOptInReplacementAndClearedInTheSameBatch() {
        val snapshot = backgroundSnapshot(
            overrides = listOf(
                bucket(
                    global, processRegion,
                    entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Pinned)),
                ),
            ),
        )
        val plan = planOverallLayoutAdoption(snapshot, client)
        val change = plan.changes.single()

        assertEquals(global, change.target.scope)
        assertTrue(change.overwritesUserOverride)
        assertFalse(change.defaultSelected)

        val patch = buildOverallLayoutAdoptionEdit(plan, setOf(change.key))!!.patch(snapshot)
        assertEquals(2, patch.operations.size)
        val adoption = patch.operations.first() as UIPlacementAdoptRecommendation
        assertEquals(global, adoption.confirmed.single().target.scope)
        val clear = patch.operations[1] as UIPlacementClearOverride
        assertEquals(global, clear.target.scope)
        assertEquals(backgroundActivity, clear.target.id)
        assertEquals(UIPlacementLeaf.Visibility, clear.leaf)
    }

    @Test fun backgroundActivityNarrowShadowsAreClearedForBothFormFactorsInOneAtomicBatch() {
        val overrides = listOf(form, regularForm, client, regularClient).map { scope ->
            bucket(
                scope, processRegion,
                entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Pinned)),
            )
        }
        val snapshot = backgroundSnapshot(overrides = overrides)
        val expectedClearScopes = listOf(form, regularForm, client, regularClient)

        for (scope in listOf(client, regularClient)) {
            val plan = planOverallLayoutAdoption(snapshot, scope)
            val change = plan.changes.single()
            assertEquals(global, change.target.scope)
            assertTrue(change.overwritesUserOverride)

            val patch = buildOverallLayoutAdoptionEdit(plan, setOf(change.key))!!.patch(snapshot)
            assertEquals(1 + expectedClearScopes.size, patch.operations.size)
            val adoption = patch.operations.first() as UIPlacementAdoptRecommendation
            assertEquals(global, adoption.confirmed.single().target.scope)
            val clears = patch.operations.drop(1).filterIsInstance<UIPlacementClearOverride>()
            assertEquals(expectedClearScopes, clears.map { it.target.scope })
            assertTrue(clears.all { it.target.id == backgroundActivity })
        }
    }

    @Test fun legacyCatalogWithoutGlobalAndroidEntryFallsBackToClientScope() {
        val clientRec = bucket(
            client, processRegion,
            entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Hidden)),
        )
        val clientPinned = bucket(
            client, processRegion,
            entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Pinned)),
        )
        val globalWeb = bucket(
            global, processRegion,
            entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Hidden, hosts = listOf("web"))),
        )
        val cases = listOf(
            // The old catalog only declares the entry at the client layer.
            snapshot(recommendation = listOf(clientRec), baseline = listOf(clientPinned)),
            // The old catalog's global entry hosts only web; Android is declared only at the client layer.
            snapshot(recommendation = listOf(globalWeb, clientRec), baseline = listOf(clientPinned)),
        )
        for (snapshot in cases) {
            val plan = planOverallLayoutAdoption(snapshot, client)
            val change = plan.changes.single()
            assertEquals(backgroundActivity, change.entryId)
            assertEquals(UIPlacementLeaf.Visibility, change.leaf)
            assertEquals(client, change.target.scope)
            assertEquals(
                listOf(
                    UIPlacementConfirmation(
                        UIPlacementTarget(client, processRegion, backgroundActivity),
                        UIPlacementLeaf.Visibility,
                    ),
                ),
                change.confirmations,
            )
            assertTrue(change.confirmations.none { it.target.scope == global })
            val patch = buildOverallLayoutAdoptionEdit(plan, setOf(change.key))!!.patch(snapshot)
            val adoption = patch.operations.single() as UIPlacementAdoptRecommendation
            assertEquals(listOf(client), adoption.confirmed.map { it.target.scope })
        }
    }

    @Test fun legacyCatalogGlobalVisibilityOrChoiceMismatchFallsBackToClientScope() {
        val visibilityMismatch = snapshot(
            recommendation = listOf(
                bucket(global, processRegion, entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Hidden))),
                bucket(form, processRegion, entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Pinned))),
            ),
            baseline = listOf(
                bucket(global, processRegion, entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Hidden))),
            ),
        )
        val choiceMismatch = snapshot(
            recommendation = listOf(
                bucket(global, processRegion, entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Hidden))),
            ),
            baseline = listOf(
                bucket(client, processRegion, entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Pinned))),
            ),
            entryChoices = listOf(
                UIPlacementEntryChoices(
                    global, processRegion, backgroundActivity,
                    visibilities = listOf(UIPlacementVisibility.Pinned),
                ),
                UIPlacementEntryChoices(
                    client, processRegion, backgroundActivity,
                    visibilities = listOf(UIPlacementVisibility.Hidden),
                ),
            ),
        )
        for (snapshot in listOf(visibilityMismatch, choiceMismatch)) {
            val plan = planOverallLayoutAdoption(snapshot, client)
            val change = plan.changes.single()
            assertEquals(UIPlacementLeaf.Visibility, change.leaf)
            assertEquals(client, change.target.scope)
            assertEquals(client, change.confirmations.single().target.scope)
            assertTrue(change.confirmations.none { it.target.scope == global })
        }
    }

    @Test fun staleNarrowBaselinesAreSyncedAfterGlobalConfirmation() {
        val recommendation = listOf(
            bucket(global, processRegion, entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Hidden))),
        )
        val narrowCases = listOf(
            Triple(
                client,
                form,
                bucket(form, processRegion, entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Pinned))),
            ),
            Triple(
                client,
                client,
                bucket(client, processRegion, entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Pinned))),
            ),
            Triple(
                regularClient,
                regularClient,
                bucket(
                    regularClient, processRegion,
                    entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Pinned)),
                ),
            ),
        )
        for ((targetScope, expectedNarrowScope, staleNarrowBaseline) in narrowCases) {
            for (globalStale in listOf(false, true)) {
                val snapshot = snapshot(
                    recommendation = recommendation,
                    baseline = listOf(
                        bucket(
                            global, processRegion,
                            entries = listOf(
                                entry(
                                    backgroundActivity,
                                    if (globalStale) UIPlacementVisibility.Pinned else UIPlacementVisibility.Hidden,
                                ),
                            ),
                        ),
                        staleNarrowBaseline,
                    ),
                )
                val plan = planOverallLayoutAdoption(snapshot, targetScope)
                val change = plan.changes.single()
                assertEquals(global, change.target.scope)
                assertEquals(UIPlacementLeaf.Visibility, change.leaf)
                assertFalse(change.overwritesUserOverride)
                assertTrue(change.defaultSelected)
                assertEquals(
                    listOf(global, expectedNarrowScope),
                    change.confirmations.map { it.target.scope },
                )
                assertTrue(change.confirmations.all { it.target.id == backgroundActivity })
                assertTrue(change.confirmations.all { it.leaf == UIPlacementLeaf.Visibility })

                val patch = buildOverallLayoutAdoptionEdit(plan, setOf(change.key))!!.patch(snapshot)
                assertEquals(1, patch.operations.size)
                assertEquals(2, (patch.operations.single() as UIPlacementAdoptRecommendation).confirmed.size)

                val applied = applyPatch(snapshot, patch)
                val replanned = planOverallLayoutAdoption(applied, targetScope)
                assertTrue(replanned.changes.toString(), replanned.changes.isEmpty())
            }
        }
    }

    @Test fun bindingAdoptionAlsoSyncsStaleNarrowVisibilityBaseline() {
        val recommendation = listOf(
            bucket(global, processRegion, entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Hidden))),
        )
        val baseline = listOf(
            bucket(
                global, processRegion,
                entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Hidden, hosts = listOf("web"))),
            ),
            bucket(
                client, processRegion,
                entries = listOf(
                    UIPlacementEntry(
                        id = backgroundActivity,
                        visibility = UIPlacementVisibility.Pinned,
                    ),
                ),
            ),
        )
        val snapshot = snapshot(recommendation = recommendation, baseline = baseline)

        val plan = planOverallLayoutAdoption(snapshot, client)
        val change = plan.changes.single()
        assertEquals(UIPlacementLeaf.Binding, change.leaf)
        assertEquals(global, change.target.scope)
        assertFalse(change.overwritesUserOverride)
        assertEquals(
            listOf(
                UIPlacementConfirmation(
                    UIPlacementTarget(global, processRegion, backgroundActivity),
                    UIPlacementLeaf.Binding,
                ),
                UIPlacementConfirmation(
                    UIPlacementTarget(client, processRegion, backgroundActivity),
                    UIPlacementLeaf.Visibility,
                ),
            ),
            change.confirmations,
        )
        val patch = buildOverallLayoutAdoptionEdit(plan, setOf(change.key))!!.patch(snapshot)
        assertEquals(1, patch.operations.size)
        val applied = applyPatch(snapshot, patch)
        assertTrue(planOverallLayoutAdoption(applied, client).changes.isEmpty())
    }

    @Test fun staleNarrowBaselinesWithUserOverridesRequireOptInAndMatchThePatchBudget() {
        val recommendation = listOf(
            bucket(global, processRegion, entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Hidden))),
        )
        val snapshot = snapshot(
            recommendation = recommendation,
            baseline = listOf(
                bucket(global, processRegion, entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Hidden))),
                bucket(form, processRegion, entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Pinned))),
                bucket(client, processRegion, entries = listOf(entry(backgroundActivity, UIPlacementVisibility.Pinned))),
            ),
            overrides = listOf(
                bucket(
                    global, processRegion,
                    entries = listOf(entry(backgroundActivity, UIPlacementVisibility.More)),
                ),
                bucket(
                    client, processRegion,
                    entries = listOf(entry(backgroundActivity, UIPlacementVisibility.More)),
                ),
                bucket(
                    regularClient, processRegion,
                    entries = listOf(entry(backgroundActivity, UIPlacementVisibility.More)),
                ),
            ),
        )

        val plan = planOverallLayoutAdoption(snapshot, client)
        val change = plan.changes.single()
        assertEquals(global, change.target.scope)
        assertEquals(UIPlacementLeaf.Visibility, change.leaf)
        assertTrue(change.overwritesUserOverride)
        assertFalse(change.defaultSelected)
        assertEquals(
            listOf(global, form, client),
            change.confirmations.map { it.target.scope },
        )
        // The narrow confirmation clears the client override inside adoptLeaf; only the global and out-of-chain
        // legacy overrides need explicit clear operations.
        assertEquals(
            listOf(
                UIPlacementTarget(global, processRegion, backgroundActivity),
                UIPlacementTarget(regularClient, processRegion, backgroundActivity),
            ),
            change.clearTargets,
        )

        val patch = buildOverallLayoutAdoptionEdit(plan, setOf(change.key))!!.patch(snapshot)
        val adoption = patch.operations.first() as UIPlacementAdoptRecommendation
        assertEquals(3, adoption.confirmed.size)
        val clears = patch.operations.drop(1).filterIsInstance<UIPlacementClearOverride>()
        assertEquals(2, clears.size)
        assertEquals(1 + clears.size, patch.operations.size)
        assertEquals(change.clearTargets, clears.map { it.target })

        val applied = applyPatch(snapshot, patch)
        assertTrue(planOverallLayoutAdoption(applied, client).changes.isEmpty())
    }

    @Test fun legacyHubUnknownScopeAndMissingSnapshotFailClosed() {
        val legacy = snapshot(recommendation = emptyList(), digest = "")
        val oldHub = planOverallLayoutAdoption(legacy, client)
        assertFalse(oldHub.available)
        assertTrue(oldHub.changes.isEmpty())
        assertNull(buildOverallLayoutAdoptionEdit(oldHub, setOf("anything")))

        assertFalse(planOverallLayoutAdoption(null, client).available)
        assertFalse(planOverallLayoutAdoption(legacy, UIPlacementScope("unknown:compact")).available)
        assertTrue(planOverallLayoutAdoption(legacy, UIPlacementScope("android:tablet")).let { !it.available })
    }

    @Test fun selectionAboveServerOperationBudgetIsRejectedRatherThanSent() {
        val entries = (0 until 64).map { index ->
            UIPlacementID("core/conversation.item-$index")
        }
        val recommendation = listOf(
            bucket(
                global, headerRegion,
                entries = entries.map { entry(it, UIPlacementVisibility.Hidden) },
            ),
        )
        val snapshot = snapshot(
            recommendation = recommendation,
            baseline = listOf(
                bucket(global, headerRegion, entries = entries.map { entry(it) }),
            ),
            overrides = listOf(
                bucket(client, headerRegion, entries = entries.map { entry(it) }),
            ),
        )
        val plan = planOverallLayoutAdoption(snapshot, client)
        assertEquals(64, plan.overrideCount)

        assertNull(buildOverallLayoutAdoptionEdit(plan, plan.changes.mapTo(hashSetOf()) { it.key }))
        val subset = plan.changes.take(63).mapTo(hashSetOf()) { it.key }
        assertNotNull(buildOverallLayoutAdoptionEdit(plan, subset))
    }

    @Test fun selectionAboveServerConfirmationBudgetIsRejectedRatherThanSent() {
        val entries = (0 until 257).map { index ->
            UIPlacementID("core/conversation.fresh-$index")
        }
        val snapshot = snapshot(
            recommendation = listOf(
                bucket(
                    global, headerRegion,
                    entries = entries.map { entry(it, UIPlacementVisibility.Pinned) },
                ),
            ),
            baseline = emptyList(),
        )
        val plan = planOverallLayoutAdoption(snapshot, client)
        assertEquals(257, plan.totalCount)

        assertNull(buildOverallLayoutAdoptionEdit(plan, plan.changes.mapTo(hashSetOf()) { it.key }))
        val withinLimit = plan.changes.take(256).mapTo(hashSetOf()) { it.key }
        assertNotNull(buildOverallLayoutAdoptionEdit(plan, withinLimit))
    }

    private fun changeKey(
        region: UIPlacementRegionID,
        id: UIPlacementID?,
        leaf: UIPlacementLeaf,
    ) = "${region.raw}:${id?.raw.orEmpty()}:${leaf.raw}"

    private fun applyPatch(
        snapshot: UIPlacementSnapshot,
        patch: UIPlacementPatch,
    ): UIPlacementSnapshot {
        var current = snapshot
        for (operation in patch.operations) {
            when (operation) {
                is UIPlacementAdoptRecommendation -> {
                    for (confirmation in operation.confirmed) {
                        current = applyConfirmation(current, confirmation)
                    }
                }
                is UIPlacementClearOverride -> {
                    require(operation.leaf == UIPlacementLeaf.Visibility) {
                        "Unsupported clear leaf ${operation.leaf}"
                    }
                    current = clearOverrideVisibility(current, operation.target)
                }
                else -> error("Unsupported operation $operation")
            }
        }
        return current
    }

    private fun applyConfirmation(
        snapshot: UIPlacementSnapshot,
        confirmation: UIPlacementConfirmation,
    ): UIPlacementSnapshot {
        val target = confirmation.target
        val id = target.id ?: error("Missing entry id for $target")
        val recommended = foldedEntry(snapshot.recommendation.baseline, target)
            ?: error("No recommendation for $target")
        return when (confirmation.leaf) {
            UIPlacementLeaf.Binding -> {
                val beforeVisibility = foldedEntry(snapshot.layout.baseline, target)?.visibility
                updateBaseline(snapshot, target.scope, target.regionId) { entries ->
                    entries.upsert(id) { entry ->
                        entry.copy(
                            binding = recommended.binding,
                            visibility = if (beforeVisibility == null) {
                                recommended.visibility
                            } else {
                                entry.visibility
                            },
                        )
                    }
                }
            }
            UIPlacementLeaf.Visibility -> {
                val updated = updateBaseline(snapshot, target.scope, target.regionId) { entries ->
                    entries.upsert(id) { entry ->
                        entry.copy(visibility = recommended.visibility)
                    }
                }
                clearOverrideVisibility(updated, target)
            }
            else -> error("Unsupported confirmation leaf ${confirmation.leaf}")
        }
    }

    private fun foldedEntry(
        buckets: List<UIPlacementBucket>,
        target: UIPlacementTarget,
    ): UIPlacementEntry? {
        val id = target.id ?: return null
        var merged: UIPlacementEntry? = null
        for (layer in uiPlacementScopeLayers(target.scope)) {
            val entry = buckets
                .firstOrNull { it.scope == layer && it.regionId == target.regionId }
                ?.entries.orEmpty()
                .firstOrNull { it.id == id } ?: continue
            merged = if (merged == null) entry else entry.copy(
                binding = entry.binding ?: merged.binding,
                visibility = entry.visibility ?: merged.visibility,
                slot = entry.slot ?: merged.slot,
                variant = entry.variant ?: merged.variant,
            )
        }
        return merged
    }

    private fun clearOverrideVisibility(
        snapshot: UIPlacementSnapshot,
        target: UIPlacementTarget,
    ): UIPlacementSnapshot =
        updateOverrides(snapshot, target.scope, target.regionId) { entries ->
            entries.mapNotNull { entry ->
                if (entry.id != target.id) return@mapNotNull entry
                entry.copy(visibility = null).takeUnless {
                    it.binding == null && it.visibility == null && it.slot == null && it.variant == null
                }
            }
        }

    private fun updateBaseline(
        snapshot: UIPlacementSnapshot,
        scope: UIPlacementScope,
        regionId: UIPlacementRegionID,
        transform: (List<UIPlacementEntry>) -> List<UIPlacementEntry>,
    ): UIPlacementSnapshot = snapshot.copy(
        layout = snapshot.layout.copy(
            baseline = updateBuckets(snapshot.layout.baseline, scope, regionId, transform),
        ),
    )

    private fun updateOverrides(
        snapshot: UIPlacementSnapshot,
        scope: UIPlacementScope,
        regionId: UIPlacementRegionID,
        transform: (List<UIPlacementEntry>) -> List<UIPlacementEntry>,
    ): UIPlacementSnapshot = snapshot.copy(
        layout = snapshot.layout.copy(
            overrides = updateBuckets(snapshot.layout.overrides, scope, regionId, transform),
        ),
    )

    private fun updateBuckets(
        buckets: List<UIPlacementBucket>,
        scope: UIPlacementScope,
        regionId: UIPlacementRegionID,
        transform: (List<UIPlacementEntry>) -> List<UIPlacementEntry>,
    ): List<UIPlacementBucket> {
        val existing = buckets.firstOrNull { it.scope == scope && it.regionId == regionId }
        val updated = (existing ?: UIPlacementBucket(scope = scope, regionId = regionId))
            .copy(entries = transform(existing?.entries.orEmpty()))
        return buckets.filterNot { it.scope == scope && it.regionId == regionId } + updated
    }

    private fun List<UIPlacementEntry>.upsert(
        id: UIPlacementID,
        transform: (UIPlacementEntry) -> UIPlacementEntry,
    ): List<UIPlacementEntry> {
        val index = indexOfFirst { it.id == id }
        return if (index < 0) {
            this + transform(UIPlacementEntry(id = id))
        } else {
            mapIndexed { position, entry -> if (position == index) transform(entry) else entry }
        }
    }
}
