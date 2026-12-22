package persona.core.contracts

import persona.core.contracts.generated.UIPlacementAdoptRecommendation
import persona.core.contracts.generated.UIPlacementBucket
import persona.core.contracts.generated.UIPlacementClearOverride
import persona.core.contracts.generated.UIPlacementConfirmation
import persona.core.contracts.generated.UIPlacementEntry
import persona.core.contracts.generated.UIPlacementEntryChoices
import persona.core.contracts.generated.UIPlacementID
import persona.core.contracts.generated.UIPlacementIndent
import persona.core.contracts.generated.UIPlacementIndentChoices
import persona.core.contracts.generated.UIPlacementLeaf
import persona.core.contracts.generated.UIPlacementOp
import persona.core.contracts.generated.UIPlacementPatch
import persona.core.contracts.generated.UIPlacementRegionID
import persona.core.contracts.generated.UIPlacementRevision
import persona.core.contracts.generated.UIPlacementScope
import persona.core.contracts.generated.UIPlacementTarget
import persona.core.contracts.generated.UIPlacementVariantID
import persona.core.contracts.generated.UIPlacementVisibility

/** Server limits: one adoption confirms at most 256 leaves and one PATCH carries at most 64 operations. */
const val UIPlacementMaxConfirmedLeaves = 256
const val UIPlacementMaxPatchOperations = 64

/** Used only to test that a global binding hosts Android; global scope itself has no host prefix. */
private val AndroidHostCheckScope = UIPlacementScope("android:compact")

/**
 * One real difference between the accepted layout at [targetScope] and the current recommendation.
 *
 * [confirmations] are the leaves sent in the single `adopt_recommendation` operation. A newly available entry can
 * confirm `binding` together with its initial `slot` and `entry_variant`; every other change confirms exactly its
 * [leaf]. [overwritesUserOverride] is true for an explicit override that masks the recommendation, so the UI leaves
 * those choices unchecked by default. [clearTargets] lists the existing override buckets to clear in the same batch;
 * for ordinary leaves it is the exact [target], while the global background-activity switch also clears legacy
 * narrower shadows.
 */
data class UIPlacementRecommendationChange(
    val key: String,
    val regionId: UIPlacementRegionID,
    val entryId: UIPlacementID?,
    val leaf: UIPlacementLeaf,
    val target: UIPlacementTarget,
    val currentValue: String? = null,
    val recommendedValue: String,
    val overwritesUserOverride: Boolean = false,
    val confirmations: List<UIPlacementConfirmation>,
    val clearTargets: List<UIPlacementTarget> = emptyList(),
) {
    val targetScope: UIPlacementScope get() = target.scope

    /** Safe baseline updates are preselected; replacing a manual override requires an explicit opt-in. */
    val defaultSelected: Boolean get() = !overwritesUserOverride
}

/** Changes for one region, in recommendation order. */
data class UIPlacementRegionRecommendationPlan(
    val regionId: UIPlacementRegionID,
    val changes: List<UIPlacementRecommendationChange>,
)

/**
 * The aggregated recommendation update for one Android client scope.
 *
 * [available] is false for a missing snapshot, an unknown scope or a Hub whose recommendation has no digest. Callers
 * hide the entry in that case instead of synthesizing a write. An empty [changes] means the accepted layout already
 * matches every applicable recommendation leaf.
 */
data class UIPlacementOverallRecommendationPlan(
    val available: Boolean,
    val scope: UIPlacementScope,
    val revision: UIPlacementRevision,
    val recommendationDigest: String,
    val regions: List<UIPlacementRegionRecommendationPlan> = emptyList(),
) {
    val changes: List<UIPlacementRecommendationChange> get() = regions.flatMap { it.changes }
    val isEmpty: Boolean get() = regions.isEmpty()
    val safeCount: Int get() = regions.sumOf { region -> region.changes.count { !it.overwritesUserOverride } }
    val overrideCount: Int get() = regions.sumOf { region -> region.changes.count { it.overwritesUserOverride } }
    val totalCount: Int get() = regions.sumOf { it.changes.size }
}

private data class EffectiveRegion(
    val entries: Map<UIPlacementID, UIPlacementEntry>,
    val limit: Int? = null,
    val variant: UIPlacementVariantID? = null,
    val indent: UIPlacementIndent? = null,
)

private data class OrderPlanInput(
    val currentCommon: List<UIPlacementID>,
    val recApplicableOrder: List<UIPlacementID>,
    val recOrder: List<UIPlacementID>,
    val initialBaselineOrder: List<UIPlacementID>,
    val ancestorOverrides: List<UIPlacementBucket>,
    val initialExactOrder: List<UIPlacementID>,
    val ancestorLocked: (UIPlacementID) -> Boolean,
)

/**
 * Pure multi-region counterpart of the Web `planRegionGroupedAdopt` and the server `adoptLeaf` semantics.
 *
 * The scope chain is global -> form factor -> client. Only regions with at least one recommendation binding for this
 * client host are managed; web-only regions and entries never produce a target. Visibility, slot and entry-variant
 * choices are intersected with the combined recommendation layers, and a leaf masked by an ancestor override is
 * omitted because a write at [scope] cannot make it visible.
 */
fun planOverallLayoutAdoption(
    snapshot: UIPlacementSnapshot?,
    scope: UIPlacementScope,
): UIPlacementOverallRecommendationPlan {
    val revision = snapshot?.layout?.revision ?: UIPlacementRevision("")
    val digest = snapshot?.recommendation?.digest.orEmpty()
    val unavailable = UIPlacementOverallRecommendationPlan(false, scope, revision, digest)
    if (snapshot == null || digest.isBlank()) return unavailable
    val layers = uiPlacementScopeLayers(scope)
    if (layers.isEmpty()) return unavailable

    val recommendation = snapshot.recommendation
    val managedRegionIds = recommendation.baseline
        .filter { it.scope in layers }
        .map { it.regionId }
        .distinct()
        .sortedBy { it.raw }

    val regionPlans = mutableListOf<UIPlacementRegionRecommendationPlan>()
    for (regionId in managedRegionIds) {
        val recLayers = layers.mapNotNull { layer ->
            recommendation.baseline.firstOrNull { it.scope == layer && it.regionId == regionId }
        }
        if (recLayers.isEmpty()) continue

        val recEntries = LinkedHashMap<UIPlacementID, UIPlacementEntry>()
        for (bucket in recLayers) {
            for (entry in bucket.entries.orEmpty()) {
                recEntries.mergeEntry(entry)
            }
        }
        val applicable = recEntries.values.any { entry ->
            entry.binding != null && placementHostsMatchScope(scope, entry.binding.hosts)
        }
        if (!applicable) continue

        val recOrder = acceptedPlacementOrder(recEntries.keys, recLayers)
        val baseLayers = layers.mapNotNull { layer ->
            snapshot.layout.baseline.firstOrNull { it.scope == layer && it.regionId == regionId }
        }
        val overrideLayers = layers.mapNotNull { layer ->
            snapshot.layout.overrides.firstOrNull { it.scope == layer && it.regionId == regionId }
        }
        val effective = foldRegion(baseLayers + overrideLayers)
        val currentOrder = acceptedPlacementOrder(effective.entries.keys, baseLayers + overrideLayers)
        val currentEntries = LinkedHashMap<UIPlacementID, UIPlacementEntry>()
        for (id in currentOrder) {
            val entry = effective.entries[id] ?: continue
            val recBinding = recEntries[id]?.binding ?: continue
            if (entry.binding == null || !placementHostsMatchScope(scope, entry.binding.hosts)) continue
            if (!placementHostsMatchScope(scope, recBinding.hosts)) continue
            if (entry.visibility !in UIPlacementVisibility.ALL) continue
            currentEntries[id] = entry
        }

        val exactOverrides = overrideLayers.filter { it.scope == scope }
        val ancestorOverrides = overrideLayers.filter { it.scope != scope }
        val choicesByEntry = if (snapshot.entryPresentation) {
            combinedEntryChoices(snapshot, regionId, layers)
        } else {
            emptyMap()
        }
        val unified = snapshot.entryPresentation
        val changes = mutableListOf<UIPlacementRecommendationChange>()

        fun hasEntryOverride(
            buckets: List<UIPlacementBucket>,
            entryId: UIPlacementID,
            leaf: UIPlacementLeaf,
        ): Boolean = buckets.any { bucket ->
            bucket.entries.orEmpty().any { entry ->
                if (entry.id != entryId) return@any false
                when (leaf) {
                    UIPlacementLeaf.Visibility -> entry.visibility in UIPlacementVisibility.ALL
                    UIPlacementLeaf.Slot -> entry.slot != null
                    UIPlacementLeaf.EntryVariant -> entry.variant != null
                    else -> false
                }
            }
        }

        fun hasOrderOverride(entryId: UIPlacementID): Boolean =
            exactOverrides.any { it.order.orEmpty().contains(entryId) }

        fun ancestorHasEntryOverride(entryId: UIPlacementID, leaf: UIPlacementLeaf): Boolean =
            hasEntryOverride(ancestorOverrides, entryId, leaf)

        val recApplicableOrder = mutableListOf<UIPlacementID>()
        for (id in recOrder) {
            val recEntry = recEntries[id] ?: continue
            val recBinding = recEntry.binding ?: continue
            if (!placementHostsMatchScope(scope, recBinding.hosts)) continue
            val choices = choicesByEntry[id]
            val currentEntry = currentEntries[id]
            val recVisibility = recEntry.visibility?.takeIf { it in UIPlacementVisibility.ALL }
            val recVisibilityAllowed = recVisibility != null &&
                (choices?.visibilities == null || recVisibility in choices.visibilities)
            val isGlobalProductSwitch = id in GlobalProductSwitchEntryIds
            val globalRecEntry = if (isGlobalProductSwitch) {
                recommendation.baseline
                    .firstOrNull { it.scope == GlobalPlacementScope && it.regionId == regionId }
                    ?.entries.orEmpty()
                    .firstOrNull { it.id == id }
            } else {
                null
            }
            val globalRecBinding = globalRecEntry?.binding
            val globalRecVisibility = globalRecEntry?.visibility?.takeIf { it in UIPlacementVisibility.ALL }
            val globalChoiceVisibilities = if (isGlobalProductSwitch) {
                combinedEntryChoices(snapshot, regionId, listOf(GlobalPlacementScope))[id]?.visibilities
            } else {
                null
            }
            val globalHostsAndroid = globalRecBinding != null &&
                placementHostsMatchScope(AndroidHostCheckScope, globalRecBinding.hosts)
            val globalRecommendationSupportsVisibility = globalHostsAndroid && recVisibility != null &&
                globalRecVisibility == recVisibility &&
                (globalChoiceVisibilities == null || recVisibility in globalChoiceVisibilities)
            val globalBaselineVisibility = snapshot.layout.baseline
                .firstOrNull { it.scope == GlobalPlacementScope && it.regionId == regionId }
                ?.entries.orEmpty()
                .firstOrNull { it.id == id }
                ?.visibility
            // A global confirmation is valid only when the global recommendation layer itself defines an Android
            // binding and the visibility it would adopt. Older catalogs that declare the entry only in form/client
            // layers fall back to the ordinary client-scope path instead of sending a rejected global target.
            val useGlobalTarget = isGlobalProductSwitch && globalHostsAndroid && if (currentEntry == null) {
                globalBaselineVisibility != null || globalRecommendationSupportsVisibility
            } else {
                globalRecommendationSupportsVisibility
            }
            val target = if (useGlobalTarget) {
                UIPlacementTarget(GlobalPlacementScope, regionId, id)
            } else {
                UIPlacementTarget(scope = scope, regionId = regionId, id = id)
            }
            val needsGlobalBinding = useGlobalTarget && run {
                val globalAccepted = foldRegion(
                    listOfNotNull(
                        snapshot.layout.baseline.firstOrNull {
                            it.scope == GlobalPlacementScope && it.regionId == regionId
                        },
                        snapshot.layout.overrides.firstOrNull {
                            it.scope == GlobalPlacementScope && it.regionId == regionId
                        },
                    ),
                ).entries[id]
                globalAccepted?.binding == null ||
                    !placementHostsMatchScope(AndroidHostCheckScope, globalAccepted.binding.hosts)
            }
            // Stale narrow baselines are not user overrides: they are rewritten in the same adoption after the
            // global confirmations. Narrow overrides at those confirmed scopes are cleared by the server adoptLeaf.
            fun globalSwitchOverrideTargets(): List<UIPlacementTarget> =
                (listOf(GlobalPlacementScope) + AndroidLegacyNarrowPlacementScopes).mapNotNull { overrideScope ->
                    val bucket = snapshot.layout.overrides.firstOrNull {
                        it.scope == overrideScope && it.regionId == regionId
                    } ?: return@mapNotNull null
                    if (hasEntryOverride(listOf(bucket), id, UIPlacementLeaf.Visibility)) {
                        UIPlacementTarget(overrideScope, regionId, id)
                    } else {
                        null
                    }
                }

            fun emittedGlobalSwitchClearTargets(
                overrideTargets: List<UIPlacementTarget>,
                narrowConfirmations: List<UIPlacementConfirmation>,
            ): List<UIPlacementTarget> {
                val confirmedScopes = narrowConfirmations.mapTo(HashSet()) { it.target.scope }
                return overrideTargets.filterNot { it.scope in confirmedScopes }
            }

            if (currentEntry == null) {
                // Binding adoption keeps an existing baseline visibility and only seeds the recommendation when the
                // baseline has none. A global binding reads only the global baseline layer.
                val baseVisibility = if (useGlobalTarget) {
                    globalBaselineVisibility
                } else {
                    baseLayers
                        .flatMap { it.entries.orEmpty() }
                        .lastOrNull { it.id == id && it.visibility != null }
                        ?.visibility
                }
                if (baseVisibility == null && !(useGlobalTarget || recVisibilityAllowed)) continue
                val narrowConfirmations = if (useGlobalTarget && recVisibility != null) {
                    staleNarrowVisibilityConfirmations(snapshot, regionId, id, recVisibility)
                } else {
                    emptyList()
                }
                val overrideTargets = if (useGlobalTarget) globalSwitchOverrideTargets() else emptyList()
                val confirmations = mutableListOf(UIPlacementConfirmation(target, UIPlacementLeaf.Binding))
                val recSlot = recEntry.slot
                if (unified && recSlot != null && choices?.slots?.contains(recSlot) == true) {
                    confirmations += UIPlacementConfirmation(target, UIPlacementLeaf.Slot)
                }
                val recEntryVariant = recEntry.variant
                if (unified && recEntryVariant != null && choices?.variants?.contains(recEntryVariant) == true) {
                    confirmations += UIPlacementConfirmation(target, UIPlacementLeaf.EntryVariant)
                }
                confirmations += narrowConfirmations
                changes += UIPlacementRecommendationChange(
                    key = changeKey(regionId, id, UIPlacementLeaf.Binding),
                    regionId = regionId,
                    entryId = id,
                    leaf = UIPlacementLeaf.Binding,
                    target = target,
                    currentValue = null,
                    recommendedValue = (baseVisibility ?: recVisibility)!!.raw,
                    overwritesUserOverride = useGlobalTarget && overrideTargets.isNotEmpty(),
                    confirmations = confirmations,
                    clearTargets = if (useGlobalTarget) {
                        emittedGlobalSwitchClearTargets(overrideTargets, narrowConfirmations)
                    } else {
                        emptyList()
                    },
                )
                continue
            }

            recApplicableOrder += id

            if (recVisibility != null && (useGlobalTarget || recVisibilityAllowed) && recVisibility != currentEntry.visibility &&
                (useGlobalTarget || !ancestorHasEntryOverride(id, UIPlacementLeaf.Visibility))
            ) {
                val narrowConfirmations = if (useGlobalTarget) {
                    staleNarrowVisibilityConfirmations(snapshot, regionId, id, recVisibility)
                } else {
                    emptyList()
                }
                val overrideTargets = if (useGlobalTarget) globalSwitchOverrideTargets() else emptyList()
                val overwrites = if (useGlobalTarget) {
                    overrideTargets.isNotEmpty()
                } else {
                    hasEntryOverride(exactOverrides, id, UIPlacementLeaf.Visibility)
                }
                val confirmations = buildList {
                    // A global visibility confirmation is only valid after Android owns the global binding.
                    if (needsGlobalBinding) add(UIPlacementConfirmation(target, UIPlacementLeaf.Binding))
                    add(UIPlacementConfirmation(target, UIPlacementLeaf.Visibility))
                    addAll(narrowConfirmations)
                }
                changes += UIPlacementRecommendationChange(
                    key = changeKey(regionId, id, UIPlacementLeaf.Visibility),
                    regionId = regionId,
                    entryId = id,
                    leaf = UIPlacementLeaf.Visibility,
                    target = target,
                    currentValue = currentEntry.visibility?.raw,
                    recommendedValue = recVisibility.raw,
                    overwritesUserOverride = overwrites,
                    confirmations = confirmations,
                    clearTargets = if (useGlobalTarget) {
                        emittedGlobalSwitchClearTargets(overrideTargets, narrowConfirmations)
                    } else {
                        emptyList()
                    },
                )
            }

            val recSlot = recEntry.slot
            if (unified && recSlot != null && choices?.slots?.contains(recSlot) == true && recSlot != currentEntry.slot &&
                !ancestorHasEntryOverride(id, UIPlacementLeaf.Slot)
            ) {
                changes += UIPlacementRecommendationChange(
                    key = changeKey(regionId, id, UIPlacementLeaf.Slot),
                    regionId = regionId,
                    entryId = id,
                    leaf = UIPlacementLeaf.Slot,
                    target = target,
                    currentValue = currentEntry.slot?.raw,
                    recommendedValue = recSlot.raw,
                    overwritesUserOverride = hasEntryOverride(exactOverrides, id, UIPlacementLeaf.Slot),
                    confirmations = listOf(UIPlacementConfirmation(target, UIPlacementLeaf.Slot)),
                )
            }

            val recEntryVariant = recEntry.variant
            if (unified && recEntryVariant != null && choices?.variants?.contains(recEntryVariant) == true &&
                recEntryVariant != currentEntry.variant &&
                !ancestorHasEntryOverride(id, UIPlacementLeaf.EntryVariant)
            ) {
                changes += UIPlacementRecommendationChange(
                    key = changeKey(regionId, id, UIPlacementLeaf.EntryVariant),
                    regionId = regionId,
                    entryId = id,
                    leaf = UIPlacementLeaf.EntryVariant,
                    target = target,
                    currentValue = currentEntry.variant?.raw,
                    recommendedValue = recEntryVariant.raw,
                    overwritesUserOverride = hasEntryOverride(exactOverrides, id, UIPlacementLeaf.EntryVariant),
                    confirmations = listOf(UIPlacementConfirmation(target, UIPlacementLeaf.EntryVariant)),
                )
            }
        }

        // Order confirmations are simulated against the server's one-entry `recommendedOrder` operation.
        val recApplicableSet = recApplicableOrder.toSet()
        val currentCommon = currentEntries.keys.filter { it in recApplicableSet }
        if (currentCommon.size > 1 && currentCommon != recApplicableOrder) {
            val baseEntryIds = baseLayers.flatMap { bucket -> bucket.entries.orEmpty().map { it.id } }.toSet()
            val initialBaselineOrder = acceptedPlacementOrder(baseEntryIds, baseLayers)
            val initialExactOrder = exactOverrides.lastOrNull()?.order.orEmpty()
            val orderConfirmations = planRecommendedOrderConfirmations(
                OrderPlanInput(
                    currentCommon = currentCommon,
                    recApplicableOrder = recApplicableOrder,
                    recOrder = recOrder,
                    initialBaselineOrder = initialBaselineOrder,
                    ancestorOverrides = ancestorOverrides,
                    initialExactOrder = initialExactOrder,
                    ancestorLocked = { id ->
                        ancestorOverrides.any { it.order.orEmpty().contains(id) }
                    },
                ),
            )
            for (id in orderConfirmations) {
                val currentPosition = currentCommon.indexOf(id)
                val recPosition = recApplicableOrder.indexOf(id)
                if (currentPosition < 0 || recPosition < 0) continue
                val target = UIPlacementTarget(scope = scope, regionId = regionId, id = id)
                changes += UIPlacementRecommendationChange(
                    key = changeKey(regionId, id, UIPlacementLeaf.Order),
                    regionId = regionId,
                    entryId = id,
                    leaf = UIPlacementLeaf.Order,
                    target = target,
                    currentValue = (currentPosition + 1).toString(),
                    recommendedValue = (recPosition + 1).toString(),
                    overwritesUserOverride = hasOrderOverride(id),
                    confirmations = listOf(UIPlacementConfirmation(target, UIPlacementLeaf.Order)),
                )
            }
        }

        var recLimit: Int? = null
        var recVariant: UIPlacementVariantID? = null
        var recHeading: Int? = null
        var recRow: Int? = null
        var recAnchor: persona.core.contracts.generated.UIPlacementIndentAnchor? = null
        for (bucket in recLayers) {
            bucket.limit?.let { recLimit = it }
            bucket.variant?.let { recVariant = it }
            bucket.indent?.let { indent ->
                indent.headingUnits?.let { recHeading = it }
                indent.rowUnits?.let { recRow = it }
                indent.anchor?.let { recAnchor = it }
            }
        }

        if (recLimit != null && effective.limit != recLimit &&
            ancestorOverrides.none { it.limit != null }
        ) {
            changes += UIPlacementRecommendationChange(
                key = changeKey(regionId, null, UIPlacementLeaf.Limit),
                regionId = regionId,
                entryId = null,
                leaf = UIPlacementLeaf.Limit,
                target = UIPlacementTarget(scope = scope, regionId = regionId),
                currentValue = effective.limit?.toString(),
                recommendedValue = recLimit.toString(),
                overwritesUserOverride = exactOverrides.any { it.limit != null },
                confirmations = listOf(
                    UIPlacementConfirmation(
                        UIPlacementTarget(scope = scope, regionId = regionId),
                        UIPlacementLeaf.Limit,
                    ),
                ),
            )
        }

        if (recVariant != null && effective.variant != recVariant &&
            ancestorOverrides.none { it.variant != null }
        ) {
            changes += UIPlacementRecommendationChange(
                key = changeKey(regionId, null, UIPlacementLeaf.Variant),
                regionId = regionId,
                entryId = null,
                leaf = UIPlacementLeaf.Variant,
                target = UIPlacementTarget(scope = scope, regionId = regionId),
                currentValue = effective.variant?.raw,
                recommendedValue = recVariant.raw,
                overwritesUserOverride = exactOverrides.any { it.variant != null },
                confirmations = listOf(
                    UIPlacementConfirmation(
                        UIPlacementTarget(scope = scope, regionId = regionId),
                        UIPlacementLeaf.Variant,
                    ),
                ),
            )
        }

        // Indent choices are declared for exactly one scope; the server validates the confirmation there.
        val indentChoice = recommendation.indentChoices?.firstOrNull {
            it.scope == scope && it.regionId == regionId
        }
        if (indentChoice != null) {
            planIndentChange(
                regionId = regionId,
                scope = scope,
                choice = indentChoice,
                recHeading = recHeading,
                recRow = recRow,
                recAnchor = recAnchor,
                current = effective.indent,
                exactOverrides = exactOverrides,
                ancestorOverrides = ancestorOverrides,
            )?.let(changes::add)
        }

        if (changes.isNotEmpty()) {
            regionPlans += UIPlacementRegionRecommendationPlan(regionId, changes)
        }
    }

    return UIPlacementOverallRecommendationPlan(
        available = true,
        scope = scope,
        revision = snapshot.layout.revision,
        recommendationDigest = digest,
        regions = regionPlans,
    )
}

/**
 * Build the single atomic adoption PATCH for the selected change keys.
 *
 * The first operation is always `adopt_recommendation`. Explicitly selected override replacements append one
 * `clear_override` per non-binding leaf so the adopted baseline is immediately visible and the whole batch shares one
 * protected-undo checkpoint. Returns null when nothing is selected or the server's 256-leaf / 64-operation budget
 * cannot represent the selection; the UI then asks the user to deselect some changes instead of sending a reject.
 */
fun buildOverallLayoutAdoptionEdit(
    plan: UIPlacementOverallRecommendationPlan,
    selectedKeys: Set<String>,
): UIPlacementOverallAdoptionEdit? {
    if (!plan.available) return null
    val selected = plan.changes.filter { it.key in selectedKeys }
    if (selected.isEmpty()) return null
    val confirmationCount = selected.sumOf { it.confirmations.size }
    val clearCount = changesWithClears(selected).sumOf { clearTargetsFor(it).size }
    if (confirmationCount > UIPlacementMaxConfirmedLeaves ||
        1 + clearCount > UIPlacementMaxPatchOperations
    ) {
        return null
    }
    return UIPlacementOverallAdoptionEdit(plan.scope, selected)
}

/** Ordinary override replacements and a binding adoption that would otherwise leave global-switch shadows. */
private fun changesWithClears(
    changes: List<UIPlacementRecommendationChange>,
): List<UIPlacementRecommendationChange> {
    val overrideChanges = changes.filter {
        it.overwritesUserOverride && it.leaf != UIPlacementLeaf.Binding
    }
    val bindingShadowChanges = changes.filter {
        it.leaf == UIPlacementLeaf.Binding && it.clearTargets.isNotEmpty()
    }
    return overrideChanges + bindingShadowChanges
}

/** Explicit global-switch shadow lists can omit the global target when only a narrow override exists. */
private fun clearTargetsFor(change: UIPlacementRecommendationChange): List<UIPlacementTarget> =
    if (change.target.scope == GlobalPlacementScope) {
        change.clearTargets
    } else {
        change.clearTargets.ifEmpty {
            if (change.overwritesUserOverride && change.leaf != UIPlacementLeaf.Binding) {
                listOf(change.target)
            } else {
                emptyList()
            }
        }
    }

/**
 * Narrow legacy baselines written by older builds shadow a global visibility confirmation. Each one is confirmed
 * after the global leaves when its own recommendation agrees with [recVisibility] and accepts Android.
 */
private fun staleNarrowVisibilityConfirmations(
    snapshot: UIPlacementSnapshot,
    regionId: UIPlacementRegionID,
    entryId: UIPlacementID,
    recVisibility: UIPlacementVisibility,
): List<UIPlacementConfirmation> = AndroidLegacyNarrowPlacementScopes.mapNotNull { narrowScope ->
    val baselineVisibility = snapshot.layout.baseline
        .firstOrNull { it.scope == narrowScope && it.regionId == regionId }
        ?.entries.orEmpty()
        .firstOrNull { it.id == entryId }
        ?.visibility
    if (baselineVisibility == null || baselineVisibility == recVisibility) return@mapNotNull null

    val narrowLayers = uiPlacementScopeLayers(narrowScope)
    val narrowRecommendation = foldRegion(
        narrowLayers.mapNotNull { layer ->
            snapshot.recommendation.baseline.firstOrNull {
                it.scope == layer && it.regionId == regionId
            }
        },
    ).entries[entryId]
    val narrowBinding = narrowRecommendation?.binding
    if (narrowRecommendation?.visibility?.takeIf { it in UIPlacementVisibility.ALL } != recVisibility) {
        return@mapNotNull null
    }
    if (narrowBinding == null || !placementHostsMatchScope(narrowScope, narrowBinding.hosts)) {
        return@mapNotNull null
    }
    val allowedVisibilities = combinedEntryChoices(snapshot, regionId, narrowLayers)[entryId]?.visibilities
    if (allowedVisibilities != null && recVisibility !in allowedVisibilities) return@mapNotNull null
    UIPlacementConfirmation(
        UIPlacementTarget(scope = narrowScope, regionId = regionId, id = entryId),
        UIPlacementLeaf.Visibility,
    )
}

/** One atomic overall recommendation adoption, without a preset tag. */
data class UIPlacementOverallAdoptionEdit(
    val scope: UIPlacementScope,
    val selectedChanges: List<UIPlacementRecommendationChange>,
) : UIPlacementEdit {
    override fun patch(preview: UIPlacementSnapshot): UIPlacementPatch {
        val confirmed = selectedChanges.flatMap { it.confirmations }
        val clears = changesWithClears(selectedChanges).flatMap { change ->
            // A binding adoption itself never clears an override; its global-switch shadows are visibility leaves.
            val clearLeaf = if (change.leaf == UIPlacementLeaf.Binding) {
                UIPlacementLeaf.Visibility
            } else {
                change.leaf
            }
            clearTargetsFor(change).map { target ->
                UIPlacementClearOverride(target = target, leaf = clearLeaf)
            }
        }
        val operations = buildList<UIPlacementOp> {
            add(
                UIPlacementAdoptRecommendation(
                    revision = preview.layout.revision,
                    recommendationDigest = preview.recommendation.digest,
                    confirmed = confirmed,
                ),
            )
            addAll(clears)
        }
        check(confirmed.size <= UIPlacementMaxConfirmedLeaves) { "Too many recommendation leaves" }
        check(operations.size <= UIPlacementMaxPatchOperations) { "Too many adoption operations" }
        return UIPlacementPatch(
            owner = preview.layout.owner,
            revision = preview.layout.revision,
            operations = operations,
        )
    }
}

private fun planIndentChange(
    regionId: UIPlacementRegionID,
    scope: UIPlacementScope,
    choice: UIPlacementIndentChoices,
    recHeading: Int?,
    recRow: Int?,
    recAnchor: persona.core.contracts.generated.UIPlacementIndentAnchor?,
    current: UIPlacementIndent?,
    exactOverrides: List<UIPlacementBucket>,
    ancestorOverrides: List<UIPlacementBucket>,
): UIPlacementRecommendationChange? {
    val target = UIPlacementTarget(scope = scope, regionId = regionId)
    val recommendedHeading = recHeading ?: choice.defaultHeadingUnits
    val recommendedRow = recRow ?: choice.defaultRowUnits
    val recommendedAnchor = recAnchor ?: choice.defaultAnchor
    val currentHeading = current?.headingUnits ?: choice.defaultHeadingUnits
    val currentRow = current?.rowUnits ?: choice.defaultRowUnits
    val currentAnchor = current?.anchor ?: choice.defaultAnchor
    val allowed = recommendedHeading in choice.minHeadingUnits..choice.maxHeadingUnits &&
        recommendedRow in choice.minRowUnits..choice.maxRowUnits &&
        recommendedAnchor in choice.anchors
    if (!allowed) return null
    val currentValue = indentValue(currentHeading, currentRow, currentAnchor.raw)
    val recommendedValue = indentValue(recommendedHeading, recommendedRow, recommendedAnchor.raw)
    if (currentValue == recommendedValue) return null
    if (ancestorOverrides.any { hasIndentFields(it.indent) }) return null
    return UIPlacementRecommendationChange(
        key = changeKey(regionId, null, UIPlacementLeaf.Indent),
        regionId = regionId,
        entryId = null,
        leaf = UIPlacementLeaf.Indent,
        target = target,
        currentValue = currentValue,
        recommendedValue = recommendedValue,
        overwritesUserOverride = exactOverrides.any { hasIndentFields(it.indent) },
        confirmations = listOf(UIPlacementConfirmation(target, UIPlacementLeaf.Indent)),
    )
}

private fun hasIndentFields(indent: UIPlacementIndent?): Boolean =
    indent != null && (indent.headingUnits != null || indent.rowUnits != null || indent.anchor != null)

private fun indentValue(heading: Int, row: Int, anchor: String): String = "$heading:$row:$anchor"

private fun changeKey(
    regionId: UIPlacementRegionID,
    entryId: UIPlacementID?,
    leaf: UIPlacementLeaf,
): String = "${regionId.raw}:${entryId?.raw.orEmpty()}:${leaf.raw}"

private fun LinkedHashMap<UIPlacementID, UIPlacementEntry>.mergeEntry(entry: UIPlacementEntry) {
    val previous = this[entry.id]
    this[entry.id] = if (previous == null) entry else entry.copy(
        binding = entry.binding ?: previous.binding,
        visibility = entry.visibility ?: previous.visibility,
        slot = entry.slot ?: previous.slot,
        variant = entry.variant ?: previous.variant,
    )
}

private fun foldRegion(buckets: List<UIPlacementBucket>): EffectiveRegion {
    val entries = LinkedHashMap<UIPlacementID, UIPlacementEntry>()
    var limit: Int? = null
    var variant: UIPlacementVariantID? = null
    var heading: Int? = null
    var row: Int? = null
    var anchor: persona.core.contracts.generated.UIPlacementIndentAnchor? = null
    for (bucket in buckets) {
        for (entry in bucket.entries.orEmpty()) entries.mergeEntry(entry)
        bucket.limit?.let { limit = it }
        bucket.variant?.let { variant = it }
        bucket.indent?.let { indent ->
            indent.headingUnits?.let { heading = it }
            indent.rowUnits?.let { row = it }
            indent.anchor?.let { anchor = it }
        }
    }
    val indent = if (heading == null && row == null && anchor == null) null
    else UIPlacementIndent(heading, row, anchor)
    return EffectiveRegion(entries, limit, variant, indent)
}

private fun combinedEntryChoices(
    snapshot: UIPlacementSnapshot,
    regionId: UIPlacementRegionID,
    layers: List<UIPlacementScope>,
): Map<UIPlacementID, UIPlacementEntryChoices> {
    val combined = HashMap<UIPlacementID, UIPlacementEntryChoices>()
    for (scope in layers) {
        for (choice in snapshot.recommendation.entryChoices.orEmpty()) {
            if (choice.scope != scope || choice.regionId != regionId) continue
            val previous = combined[choice.id]
            combined[choice.id] = choice.copy(
                slots = choice.slots ?: previous?.slots,
                variants = choice.variants ?: previous?.variants,
                visibilities = choice.visibilities ?: previous?.visibilities,
            )
        }
    }
    return combined
}

/** Mirror of `acceptedPlacementOrder`: each order permutes the IDs it names in their occupied positions. */
private fun acceptedPlacementOrder(
    ids: Iterable<UIPlacementID>,
    layers: List<UIPlacementBucket>,
): List<UIPlacementID> {
    val positions = LinkedHashSet<UIPlacementID>()
    ids.forEach(positions::add)
    for (bucket in layers) {
        bucket.order.orEmpty().forEach(positions::add)
    }
    for (bucket in layers) {
        val order = bucket.order?.takeIf { it.isNotEmpty() } ?: continue
        val distinct = order.distinct()
        val ranked = distinct.toSet()
        val remaining = ArrayDeque(distinct)
        val reordered = positions.map { id -> if (id in ranked) remaining.removeFirst() else id }
        positions.clear()
        positions.addAll(reordered)
    }
    return positions.toList()
}

private fun permuteOrder(
    ids: List<UIPlacementID>,
    order: List<UIPlacementID>?,
): List<UIPlacementID> {
    if (order.isNullOrEmpty()) return ids
    val members = ids.toSet()
    val ordered = order.filter { it in members }.distinct()
    if (ordered.isEmpty()) return ids
    val ranked = ordered.toSet()
    var next = 0
    return ids.map { id -> if (id in ranked) ordered[next++] else id }
}

/** Exact mirror of server `recommendedOrder(before, recommended, id)` for one adopted order leaf. */
private fun applyRecommendedOrder(
    before: List<UIPlacementID>,
    recommended: List<UIPlacementID>,
    id: UIPlacementID,
): List<UIPlacementID> {
    val from = before.indexOf(id)
    if (from < 0) return before
    val at = recommended.indexOf(id)
    if (at < 0) return before
    for (index in at + 1 until recommended.size) {
        val anchor = recommended[index]
        if (anchor in before) return moveOne(before, from, id, anchor, after = false)
    }
    for (index in at - 1 downTo 0) {
        val anchor = recommended[index]
        if (anchor in before) return moveOne(before, from, id, anchor, after = true)
    }
    return before
}

private fun moveOne(
    ids: List<UIPlacementID>,
    from: Int,
    id: UIPlacementID,
    anchor: UIPlacementID,
    after: Boolean,
): List<UIPlacementID> {
    val result = ids.toMutableList()
    result.removeAt(from)
    val anchorIndex = result.indexOf(anchor)
    result.add(if (after) anchorIndex + 1 else anchorIndex, id)
    return result
}

private fun countOrderInversions(actual: List<UIPlacementID>, target: List<UIPlacementID>): Int {
    val rank = target.withIndex().associate { (index, id) -> id to index }
    var inversions = 0
    for (i in actual.indices) {
        for (j in i + 1 until actual.size) {
            if ((rank[actual[i]] ?: return inversions) > (rank[actual[j]] ?: return inversions)) inversions++
        }
    }
    return inversions
}

private fun longestCommonSubsequence(
    current: List<UIPlacementID>,
    desired: List<UIPlacementID>,
): Set<UIPlacementID> {
    val m = current.size
    val n = desired.size
    val dp = Array(m + 1) { IntArray(n + 1) }
    for (i in m - 1 downTo 0) {
        for (j in n - 1 downTo 0) {
            dp[i][j] = if (current[i] == desired[j]) dp[i + 1][j + 1] + 1
            else maxOf(dp[i + 1][j], dp[i][j + 1])
        }
    }
    val kept = HashSet<UIPlacementID>()
    var i = 0
    var j = 0
    while (i < m && j < n) {
        when {
            current[i] == desired[j] -> {
                kept += current[i]
                i++
                j++
            }
            dp[i + 1][j] >= dp[i][j + 1] -> i++
            else -> j++
        }
    }
    return kept
}

/**
 * Plan the sequence of order confirmations that transforms the current effective order into the recommendation.
 * Port of the Web planner: it compares three deterministic candidate strategies and picks the one with the fewest
 * remaining inversions, then the fewest confirmations. Entries locked by an ancestor order override are never moved.
 */
private fun planRecommendedOrderConfirmations(input: OrderPlanInput): List<UIPlacementID> {
    val current = input.currentCommon
    val desired = input.recApplicableOrder
    if (current.size <= 1) return emptyList()
    if (current == desired) return emptyList()

    val applicable = desired.toSet()
    val useBaseline = current.all { it in input.initialBaselineOrder }
    val startBase = if (useBaseline) input.initialBaselineOrder else current
    val startExact = if (useBaseline) input.initialExactOrder else emptyList()

    fun effectiveCommon(base: List<UIPlacementID>, exact: List<UIPlacementID>): List<UIPlacementID> {
        var order = base
        for (bucket in input.ancestorOverrides) order = permuteOrder(order, bucket.order)
        order = permuteOrder(order, exact)
        return order.filter { it in applicable }
    }

    fun runSequence(confirmed: List<UIPlacementID>): Triple<List<UIPlacementID>, Int, Int> {
        var base = startBase
        var exact = startExact
        for (id in confirmed) {
            base = applyRecommendedOrder(base, input.recOrder, id)
            exact = exact.filter { it != id }
        }
        val result = effectiveCommon(base, exact)
        val inversions = countOrderInversions(result, desired)
        val sameIndex = confirmed.count { id -> current.indexOf(id) == desired.indexOf(id) }
        return Triple(confirmed, inversions, sameIndex)
    }

    val keptInPlace = longestCommonSubsequence(current, desired)
    val lcsConfirmed = mutableListOf<UIPlacementID>()
    for (index in desired.indices.reversed()) {
        val id = desired[index]
        if (id !in keptInPlace && !input.ancestorLocked(id)) lcsConfirmed += id
    }
    val candidates = mutableListOf(runSequence(lcsConfirmed))

    fun suffixPass(adjacent: Boolean): Triple<List<UIPlacementID>, Int, Int> {
        val confirmed = mutableListOf<UIPlacementID>()
        val seen = HashSet<UIPlacementID>()
        var base = startBase
        var exact = startExact

        fun confirmOne(id: UIPlacementID) {
            if (!seen.add(id) || input.ancestorLocked(id)) return
            confirmed += id
            base = applyRecommendedOrder(base, input.recOrder, id)
            exact = exact.filter { it != id }
        }

        fun sweep() {
            for (index in desired.size - 2 downTo 0) {
                val id = desired[index]
                val next = desired[index + 1]
                if (input.ancestorLocked(id)) continue
                val effective = effectiveCommon(base, exact)
                val position = effective.indexOf(id)
                val nextPosition = effective.indexOf(next)
                val needsMove = if (adjacent) position != nextPosition - 1 else position > nextPosition
                if (needsMove) confirmOne(id)
            }
        }

        sweep()
        if (countOrderInversions(effectiveCommon(base, exact), desired) > 0) {
            for (index in desired.indices.reversed()) {
                val id = desired[index]
                if (!input.ancestorLocked(id) && id in exact) confirmOne(id)
            }
            sweep()
        }
        return runSequence(confirmed)
    }

    candidates += suffixPass(adjacent = false)
    candidates += suffixPass(adjacent = true)
    val best = candidates.minWithOrNull(
        compareBy<Triple<List<UIPlacementID>, Int, Int>> { it.second }
            .thenBy { it.first.size }
            .thenBy { it.third },
    ) ?: return emptyList()
    return best.first
}
