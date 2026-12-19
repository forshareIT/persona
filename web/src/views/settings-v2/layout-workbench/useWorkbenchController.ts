import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { t } from "../../../i18n";
import { getOverviewPrefs, saveOverview } from "../../../lib/overview-cards";
import { getSidebarPrefs, resetSidebarPrefs, restoreSidebarPrefs } from "../../../lib/sidebar-pages";
import {
  uIPlacementID,
  uIPlacementRegionID,
  type UIPlacementIndent,
  type UIPlacementScope,
  type UIPlacementVisibility,
} from "../../../lib/ui-placements-wire";
import { toast } from "../../../ui/atoms";
import { DEFAULT_SIDEBAR_CONVERSATION_INDENT } from "../../sidebar-placements";
import { COMPOSER_ACTIONS_REGION } from "../../chat/composer-actions-placements";
import { COMPOSER_SAVED_PROMPTS_REGION } from "../../chat/composer-saved-prompt-placements";
import { OVERVIEW_SECTION_BY_PLACEMENT_ID, type WorkbenchRegionDef } from "../interface-layout-catalog";
import { captureTargetBeforeCopy, layoutHistoryStore } from "../interface-layout-history";
import {
  applyOptimisticPlacementEdits,
  buildAdoptAndReorderOps,
  buildAdoptEntryOps,
  buildEntryDestinationOps,
  buildEntryVariantOps,
  buildOverviewMovePrefs,
  buildOverviewResetPrefs,
  buildOverviewStepPrefs,
  buildOverviewVisibilityPrefs,
  buildReorderOps,
  buildResetEntryOps,
  buildResetIndentOps,
  buildResetRegionOps,
  buildSetIndentOp,
  buildSetVariantOp,
  type ComposerDestination,
  type ResolvedSavedPromptPlacement,
  type ResolvedWorkbenchItem,
  type ResolvedWorkbenchRegion,
} from "../interface-layout-model";
import { reorderableOrderOf } from "./projection";
import { planCopyScopeDiff, type CopyScopeDiffPlan } from "./scope-diff";
import {
  buildCanvasComposerDropOps,
  type CanvasComposerDropRequest,
  type ComposerDropZone,
} from "./useCanvasDrag";
import { useWorkbenchLayout, type PendingPublicPreview } from "./useWorkbenchLayout";
import { scopeLabelFor, useWorkbenchNavigation, type InterfaceLayoutPageProps } from "./useWorkbenchNavigation";
import { useWorkbenchPersistence } from "./useWorkbenchPersistence";
import { useWorkbenchRestore } from "./useWorkbenchRestore";
import { useWorkbenchSidebar } from "./useWorkbenchSidebar";

export function useWorkbenchController(props: InterfaceLayoutPageProps = {}) {
  const [pendingPreview, setPendingPreview] = useState<PendingPublicPreview | null>(null);
  const indentDebounceRef = useRef<{
    timer: ReturnType<typeof setTimeout>;
    regionId: string;
    scope: UIPlacementScope;
    indent: UIPlacementIndent;
  } | null>(null);
  const navigation = useWorkbenchNavigation(props);
  const layout = useWorkbenchLayout(navigation, pendingPreview);
  const persistence = useWorkbenchPersistence(layout, setPendingPreview);
  const sidebar = useWorkbenchSidebar(layout.sidebarPrefs, persistence.applyLocalEdit);
  const restore = useWorkbenchRestore(layout, persistence, navigation.toolbar);
  const {
    snapshot, displaySnapshot, privateSnapshot, sidebarPrefs, overviewPrefs, shownManagerId,
    effectiveScope, resolvedRegions, regionsById, privateResolved, publicWritable, privateWritable,
  } = layout;
  const { runPlacementPatch, runPrivatePlacementPatch, applyLocalEdit, saving, privateSaving } = persistence;
  const { restoringAll, restoringHistoryId, retryingSource } = restore;
  const { closeMenu, setConfirmClearHistory } = navigation.toolbar;
  const { pendingCopyTarget, setPendingCopyTarget } = navigation;
  const restoring = restoringAll || restoringHistoryId !== null || retryingSource !== null;
  const canWritePlacements = publicWritable && !saving && !restoring;
  const canWritePrivate = privateWritable && !privateSaving && !restoring;
  const canResetRegion = ({ region, modified }: ResolvedWorkbenchRegion) =>
    modified && (region.owner === "navigation" || canWritePlacements);
  const canResetIndent = (resolved: ResolvedWorkbenchRegion) =>
    Boolean(
      canWritePlacements &&
        resolved.indentChoices &&
        (resolved.indentOverridden ||
          (resolved.indent &&
            (resolved.indent.heading_units !== DEFAULT_SIDEBAR_CONVERSATION_INDENT.heading_units ||
              resolved.indent.row_units !== DEFAULT_SIDEBAR_CONVERSATION_INDENT.row_units ||
              resolved.indent.anchor !== resolved.indentChoices.default_anchor))),
    );
  const canResetEntry = (region: WorkbenchRegionDef, entry: ResolvedWorkbenchItem) =>
    Boolean(
      canWritePlacements &&
      displaySnapshot &&
      entry.overridden &&
      buildResetEntryOps(uIPlacementRegionID(region.id), uIPlacementID(entry.item.id), displaySnapshot, effectiveScope).length > 0,
    );

  const handleVisibilityChange = useCallback(
    (region: WorkbenchRegionDef, entry: ResolvedWorkbenchItem, visibility: UIPlacementVisibility) => {
      if (entry.source === "protected" || entry.source === "bundled" || entry.item.visibilityLocked || !snapshot) return;
      const region_id = uIPlacementRegionID(region.id);
      const id = uIPlacementID(entry.item.id);
      const undoLabel = t("settings-ui-layout.undo_saved_item", { item: t(entry.item.titleKey) });
      if (entry.source === "adoptable") {
        void runPlacementPatch(buildAdoptEntryOps(snapshot, region_id, id, visibility), { undoLabel });
        return;
      }
      void runPlacementPatch([{ op: "set_visibility", target: { region_id, id }, visibility }], { undoLabel });
    },
    [runPlacementPatch, snapshot],
  );

  const handleEntryDestinationChange = useCallback(
    (region: WorkbenchRegionDef, entry: ResolvedWorkbenchItem, destination: ComposerDestination) => {
      if (!snapshot) return;
      const ops = buildEntryDestinationOps(snapshot, uIPlacementRegionID(region.id), entry, destination, effectiveScope);
      if (!ops.length) return;
      void runPlacementPatch(ops, {
        undoLabel: t("settings-ui-layout.undo_saved_item", { item: t(entry.item.titleKey) }),
      });
    },
    [effectiveScope, runPlacementPatch, snapshot],
  );

  const handleEntryVariantChange = useCallback(
    (region: WorkbenchRegionDef, entry: ResolvedWorkbenchItem, variantId: string) => {
      if (!snapshot) return;
      const ops = buildEntryVariantOps(snapshot, uIPlacementRegionID(region.id), entry, variantId);
      if (!ops.length) return;
      void runPlacementPatch(ops, {
        undoLabel: t("settings-ui-layout.undo_saved_item", { item: t(entry.item.titleKey) }),
      });
    },
    [runPlacementPatch, snapshot],
  );

  const handleResetEntry = useCallback(
    (region: WorkbenchRegionDef, entry: ResolvedWorkbenchItem) => {
      if (!snapshot) return;
      const ops = buildResetEntryOps(uIPlacementRegionID(region.id), uIPlacementID(entry.item.id), snapshot, effectiveScope);
      if (!ops.length) return;
      const label = t("settings-ui-layout.reset_entry_done", { item: t(entry.item.titleKey) });
      void runPlacementPatch(ops, {
        successToast: label,
        undoLabel: label,
      });
    },
    [effectiveScope, runPlacementPatch, snapshot],
  );

  const handleReorder = useCallback(
    (resolved: ResolvedWorkbenchRegion, itemId: string, direction: -1 | 1) => {
      const regionId = uIPlacementRegionID(resolved.region.id);
      const targetId = uIPlacementID(itemId);
      const pos = direction > 0 ? "after" : "before";
      const entry = resolved.items.find((row) => row.item.id === itemId);
      const undoLabel = entry
        ? t("settings-ui-layout.undo_reordered_item", { item: t(entry.item.titleKey) })
        : t("settings-ui-layout.undo_saved_generic");
      const liveIds = resolved.liveEntryIds;
      const liveIdx = liveIds.indexOf(targetId);
      const liveNextIdx = liveIdx + direction;
      // When moving a live entry within live entries, emit pure move_before without adopting unrelated entries.
      if (liveIdx >= 0 && liveNextIdx >= 0 && liveNextIdx < liveIds.length) {
        const ops = buildReorderOps(regionId, liveIds, liveIds[liveIdx]!, liveIds[liveNextIdx]!, pos);
        if (ops.length) void runPlacementPatch(ops, { undoLabel });
        return;
      }
      const { order, adoptable } = reorderableOrderOf(resolved);
      const idx = order.indexOf(targetId);
      const nextIdx = idx + direction;
      if (idx < 0 || nextIdx < 0 || nextIdx >= order.length || !snapshot) return;
      const ops = buildAdoptAndReorderOps(snapshot, regionId, order, adoptable, order[idx]!, order[nextIdx]!, pos);
      if (ops.length) void runPlacementPatch(ops, { undoLabel });
    },
    [runPlacementPatch, snapshot],
  );

  const handleMoveItem = useCallback(
    (resolved: ResolvedWorkbenchRegion, fromId: string, toId: string, pos: "before" | "after") => {
      const regionId = uIPlacementRegionID(resolved.region.id);
      const fromPid = uIPlacementID(fromId);
      const toPid = uIPlacementID(toId);
      const entry = resolved.items.find((row) => row.item.id === fromId);
      const undoLabel = entry
        ? t("settings-ui-layout.undo_reordered_item", { item: t(entry.item.titleKey) })
        : t("settings-ui-layout.undo_saved_generic");
      if (resolved.liveEntryIds.includes(fromPid) && resolved.liveEntryIds.includes(toPid)) {
        const ops = buildReorderOps(regionId, resolved.liveEntryIds, fromPid, toPid, pos);
        if (ops.length) void runPlacementPatch(ops, { undoLabel });
        return;
      }
      const { order, adoptable } = reorderableOrderOf(resolved);
      if (!snapshot) return;
      const ops = buildAdoptAndReorderOps(snapshot, regionId, order, adoptable, fromPid, toPid, pos);
      if (ops.length) void runPlacementPatch(ops, { undoLabel });
    },
    [runPlacementPatch, snapshot],
  );

  // Canvas cross-slot drag & drop commit: one atomic PATCH for set_visibility + set_slot + move_before (#28869 Phase 12-2).
  const handleCanvasComposerDrop = useCallback(
    (request: CanvasComposerDropRequest) => {
      if (!snapshot || !canWritePlacements) return;
      const regionId = request.subject.kind === "placement" ? request.subject.regionId : COMPOSER_ACTIONS_REGION;
      const resolved = regionsById.get(regionId);
      if (!resolved) return;
      const ops = buildCanvasComposerDropOps(snapshot, resolved, effectiveScope, request);
      if (!ops.length) return;
      const entryId = request.subject.kind === "placement" ? request.subject.entryId : "";
      const entry = resolved.items.find((row) => row.item.id === entryId);
      const undoLabel = entry
        ? t("settings-ui-layout.undo_moved_item", { item: t(entry.item.titleKey) })
        : t("settings-ui-layout.undo_saved_generic");
      void runPlacementPatch(ops, { undoLabel });
    },
    [canWritePlacements, effectiveScope, regionsById, runPlacementPatch, snapshot],
  );

  // Keyboard & button non-drag alternative: reorder a Composer item within its current slot (#28869 Phase 12-2).
  const handleComposerStepOrder = useCallback(
    (entryId: string, direction: -1 | 1) => {
      if (!snapshot || !canWritePlacements) return;
      const composerResolved = regionsById.get(COMPOSER_ACTIONS_REGION);
      if (!composerResolved) return;
      const entry = composerResolved.items.find((row) => row.item.id === entryId);
      if (!entry || entry.source === "protected" || entry.source === "bundled") return;
      const slotPeers = composerResolved.items.filter(
        (row) =>
          !row.item.hostProtected &&
          (row.source === "live" || row.source === "adoptable") &&
          row.item.id !== "core/composer.open-attachments" &&
          row.visibility === entry.visibility &&
          (row.visibility !== "pinned" || row.slot === entry.slot),
      );
      const idx = slotPeers.findIndex((row) => row.item.id === entryId);
      const neighbor = slotPeers[idx + direction];
      if (idx < 0 || !neighbor) return;
      handleMoveItem(composerResolved, entryId, neighbor.item.id, direction > 0 ? "after" : "before");
    },
    [canWritePlacements, handleMoveItem, regionsById, snapshot],
  );

  // Keyboard & button non-drag alternative: switch a Composer item between in-composer and bottom-bar (#28869 Phase 12-2).
  const handleComposerSwitchSlot = useCallback(
    (entryId: string, destination: ComposerDropZone) => {
      if (!snapshot || !canWritePlacements) return;
      const composerResolved = regionsById.get(COMPOSER_ACTIONS_REGION);
      if (!composerResolved) return;
      const entry = composerResolved.items.find((row) => row.item.id === entryId);
      if (!entry) return;
      handleEntryDestinationChange(composerResolved.region, entry, destination);
    },
    [canWritePlacements, handleEntryDestinationChange, regionsById, snapshot],
  );

  const handleLimitChange = useCallback(
    (region: WorkbenchRegionDef, limit: number) => {
      void runPlacementPatch([{ op: "set_limit", target: { region_id: uIPlacementRegionID(region.id) }, limit }], {
        undoLabel: t("settings-ui-layout.undo_saved_area", { area: t(region.titleKey) }),
      });
    },
    [runPlacementPatch],
  );

  const cancelIndentDebounce = useCallback(() => {
    if (indentDebounceRef.current) {
      clearTimeout(indentDebounceRef.current.timer);
      indentDebounceRef.current = null;
    }
  }, []);

  useEffect(() => {
    cancelIndentDebounce();
    return cancelIndentDebounce;
  }, [cancelIndentDebounce, effectiveScope]);

  const handleVariantChange = useCallback(
    (region: WorkbenchRegionDef, variantId: string) => {
      void runPlacementPatch([buildSetVariantOp(uIPlacementRegionID(region.id), variantId)], {
        undoLabel: t("settings-ui-layout.undo_saved_area", { area: t(region.titleKey) }),
      });
    },
    [runPlacementPatch],
  );

  const handleIndentChange = useCallback(
    (region: WorkbenchRegionDef, patch: UIPlacementIndent) => {
      if (!snapshot || !publicWritable || restoring) return;
      const regionId = uIPlacementRegionID(region.id);
      const pending = indentDebounceRef.current;
      const merged: UIPlacementIndent =
        pending && pending.regionId === region.id && pending.scope === effectiveScope
          ? { ...pending.indent, ...patch }
          : { ...patch };
      cancelIndentDebounce();
      const op = buildSetIndentOp(regionId, merged);
      setPendingPreview({
        baseSnapshot: snapshot,
        scope: effectiveScope,
        snapshot: applyOptimisticPlacementEdits(snapshot, effectiveScope, [op]),
      });
      const timer = setTimeout(() => {
        indentDebounceRef.current = null;
        void runPlacementPatch([op], {
          undoLabel: t("settings-ui-layout.undo_saved_area", { area: t(region.titleKey) }),
        });
      }, 180);
      indentDebounceRef.current = { timer, regionId: region.id, scope: effectiveScope, indent: merged };
    },
    [cancelIndentDebounce, effectiveScope, publicWritable, restoring, runPlacementPatch, snapshot],
  );

  const handleResetIndent = useCallback(
    (region: WorkbenchRegionDef) => {
      if (!snapshot || !canWritePlacements) return;
      cancelIndentDebounce();
      const ops = buildResetIndentOps(uIPlacementRegionID(region.id), snapshot, effectiveScope);
      if (!ops.length) {
        setPendingPreview(null);
        return;
      }
      const label = t("settings-ui-layout.reset_indent_done");
      void runPlacementPatch(ops, {
        successToast: label,
        undoLabel: label,
      });
    },
    [canWritePlacements, cancelIndentDebounce, effectiveScope, runPlacementPatch, snapshot],
  );

  // Overview cards single-writer handlers (exclusively delegates to overview-cards.ts / `/navigation.overview`, zero ui_placements writes).
  const handleOverviewVisibilityChange = useCallback(
    (itemId: string, visibility: UIPlacementVisibility) => {
      const section = OVERVIEW_SECTION_BY_PLACEMENT_ID[itemId];
      if (!section) return;
      const before = [...getOverviewPrefs()];
      applyLocalEdit(
        () => saveOverview(buildOverviewVisibilityPrefs(before, section, visibility === "hidden")),
        {
          label: t("settings-ui-layout.undo_saved_area", { area: t("settings-ui-layout.slot_overview_cards") }),
          undo: () => saveOverview(before),
        },
      );
    },
    [applyLocalEdit],
  );

  const handleOverviewReorder = useCallback(
    (itemId: string, direction: -1 | 1) => {
      const section = OVERVIEW_SECTION_BY_PLACEMENT_ID[itemId];
      if (!section) return;
      const before = [...getOverviewPrefs()];
      applyLocalEdit(
        () => saveOverview(buildOverviewStepPrefs(before, section, direction)),
        {
          label: t("settings-ui-layout.undo_saved_area", { area: t("settings-ui-layout.slot_overview_cards") }),
          undo: () => saveOverview(before),
        },
      );
    },
    [applyLocalEdit],
  );

  const handleOverviewMoveItem = useCallback(
    (fromId: string, toId: string, pos: "before" | "after") => {
      const fromSection = OVERVIEW_SECTION_BY_PLACEMENT_ID[fromId];
      const toSection = OVERVIEW_SECTION_BY_PLACEMENT_ID[toId];
      if (!fromSection || !toSection || fromSection === toSection) return;
      const before = [...getOverviewPrefs()];
      applyLocalEdit(
        () => saveOverview(buildOverviewMovePrefs(before, fromSection, toSection, pos)),
        {
          label: t("settings-ui-layout.undo_saved_area", { area: t("settings-ui-layout.slot_overview_cards") }),
          undo: () => saveOverview(before),
        },
      );
    },
    [applyLocalEdit],
  );

  const handleResetRegion = useCallback(
    (resolved: ResolvedWorkbenchRegion) => {
      const { region } = resolved;
      if (region.id === "core/navigation.sidebar-pages") {
        const before = getSidebarPrefs();
        applyLocalEdit(
          () => resetSidebarPrefs(),
          {
            label: t("settings-ui-layout.reset_slot_done", { area: t(region.titleKey) }),
            undo: () => restoreSidebarPrefs(before),
          },
        );
        toast(t("settings-ui-layout.reset_slot_done", { area: t(region.titleKey) }), "ok");
        return;
      }
      if (region.id === "core/overview.cards-and-sections") {
        const before = [...getOverviewPrefs()];
        applyLocalEdit(
          () => saveOverview(buildOverviewResetPrefs(before)),
          {
            label: t("settings-ui-layout.reset_slot_done", { area: t(region.titleKey) }),
            undo: () => saveOverview(before),
          },
        );
        toast(t("settings-ui-layout.reset_slot_done", { area: t(region.titleKey) }), "ok");
        return;
      }
      if (!snapshot) return;
      cancelIndentDebounce();
      const recognized = new Set(region.items.filter((i) => !i.hostProtected).map((i) => i.id as string));
      const ops = buildResetRegionOps(uIPlacementRegionID(region.id), snapshot, effectiveScope, recognized);
      if (!ops.length) return;
      const label = t("settings-ui-layout.reset_slot_done", { area: t(region.titleKey) });
      void runPlacementPatch(ops, {
        successToast: label,
        undoLabel: label,
      });
    },
    [effectiveScope, applyLocalEdit, cancelIndentDebounce, runPlacementPatch, snapshot],
  );

  const copyDiffPlan = useMemo<CopyScopeDiffPlan | null>(() => {
    if (!pendingCopyTarget || !snapshot) return null;
    return planCopyScopeDiff(snapshot, resolvedRegions, effectiveScope, pendingCopyTarget);
  }, [effectiveScope, pendingCopyTarget, resolvedRegions, snapshot]);

  const handleRequestCopyToScope = useCallback(
    (targetScope: UIPlacementScope) => {
      closeMenu("copy");
      if (!snapshot || targetScope === effectiveScope) return;
      setPendingCopyTarget(targetScope);
    },
    [closeMenu, effectiveScope, setPendingCopyTarget, snapshot],
  );

  const handleCancelCopyToScope = useCallback(() => {
    setPendingCopyTarget(null);
  }, [setPendingCopyTarget]);

  const handleConfirmCopyToScope = useCallback(async () => {
    if (!copyDiffPlan || !snapshot) return;
    const { targetScope, operations } = copyDiffPlan;
    if (!operations.length) {
      setPendingCopyTarget(null);
      toast(t("settings-ui-layout.copy_scope_noop", { target: scopeLabelFor(targetScope) }), "info");
      return;
    }
    // Capture a pre-copy snapshot of the destination scope before committing (Phase 12-6 / design §6.2).
    const beforeCopy = captureTargetBeforeCopy({
      targetScope,
      publicSnapshot: snapshot,
      privateSnapshot,
      managerId: shownManagerId,
      sidebarPrefs,
      overviewPrefs,
    });
    layoutHistoryStore.captureBeforeAction(beforeCopy.scope, beforeCopy.payload, "pre_edit");

    const doneLabel = t("settings-ui-layout.copy_scope_done", { target: scopeLabelFor(targetScope) });
    const result = await runPlacementPatch(operations, {
      scope: targetScope,
      skipHistory: true,
      successToast: doneLabel,
      undoLabel: doneLabel,
    });
    if (result?.status === "saved") {
      setPendingCopyTarget(null);
    }
  }, [
    copyDiffPlan,
    overviewPrefs,
    privateSnapshot,
    runPlacementPatch,
    setPendingCopyTarget,
    shownManagerId,
    sidebarPrefs,
    snapshot,
  ]);

  // Alias kept for direct controller callers; opens confirmation diff dialog first (#28869 Phase 12-5).
  const handleCopyToScope = handleRequestCopyToScope;

  const handlePrivateVisibilityChange = useCallback(
    (entry: ResolvedSavedPromptPlacement, visibility: UIPlacementVisibility) => {
      if (!privateSnapshot) return;
      const undoLabel = entry.name
        ? t("settings-ui-layout.undo_saved_item", { item: `/${entry.name}` })
        : t("settings-ui-layout.undo_saved_generic");
      if (entry.source === "adoptable") {
        void runPrivatePlacementPatch(
          buildAdoptEntryOps(privateSnapshot, COMPOSER_SAVED_PROMPTS_REGION, entry.id, visibility),
          { undoLabel },
        );
        return;
      }
      void runPrivatePlacementPatch(
        [{ op: "set_visibility", target: { region_id: COMPOSER_SAVED_PROMPTS_REGION, id: entry.id }, visibility }],
        { undoLabel },
      );
    },
    [privateSnapshot, runPrivatePlacementPatch],
  );

  const handlePrivateReorder = useCallback(
    (itemId: string, direction: -1 | 1) => {
      const liveIds = privateResolved.liveEntryIds;
      const idx = liveIds.indexOf(uIPlacementID(itemId));
      const nextIdx = idx + direction;
      if (idx < 0 || nextIdx < 0 || nextIdx >= liveIds.length) return;
      const ops = buildReorderOps(
        COMPOSER_SAVED_PROMPTS_REGION,
        liveIds,
        liveIds[idx]!,
        liveIds[nextIdx]!,
        direction > 0 ? "after" : "before",
      );
      if (ops.length) {
        void runPrivatePlacementPatch(ops, {
          undoLabel: t("settings-ui-layout.undo_saved_area", { area: t("settings-ui-layout.slot_composer_saved_prompts") }),
        });
      }
    },
    [privateResolved.liveEntryIds, runPrivatePlacementPatch],
  );

  const handlePrivateMoveItem = useCallback(
    (fromId: string, toId: string, pos: "before" | "after") => {
      const ops = buildReorderOps(
        COMPOSER_SAVED_PROMPTS_REGION,
        privateResolved.liveEntryIds,
        uIPlacementID(fromId),
        uIPlacementID(toId),
        pos,
      );
      if (ops.length) {
        void runPrivatePlacementPatch(ops, {
          undoLabel: t("settings-ui-layout.undo_saved_area", { area: t("settings-ui-layout.slot_composer_saved_prompts") }),
        });
      }
    },
    [privateResolved.liveEntryIds, runPrivatePlacementPatch],
  );

  const handleResetPrivateSavedPrompts = useCallback(() => {
    if (!privateSnapshot) return;
    const recognized = new Set(privateResolved.items.map((item) => item.id as string));
    const ops = buildResetRegionOps(COMPOSER_SAVED_PROMPTS_REGION, privateSnapshot, effectiveScope, recognized);
    if (!ops.length) return;
    const label = t("settings-ui-layout.reset_slot_done", {
      area: t("settings-ui-layout.slot_composer_saved_prompts"),
    });
    void runPrivatePlacementPatch(ops, {
      successToast: label,
      undoLabel: label,
    });
  }, [effectiveScope, privateResolved.items, privateSnapshot, runPrivatePlacementPatch]);

  return {
    navigation, layout, sidebar, restore,
    status: {
      canWritePlacements, canWritePrivate, canResetRegion, canResetIndent, canResetEntry,
      canResetPrivate: canWritePrivate && privateResolved.modified,
      busy: saving || privateSaving || restoring || persistence.undoing,
      conflictNotice: persistence.conflictNotice,
      dismissConflict: () => persistence.setConflictNotice(null),
      privateConflictNotice: persistence.privateConflictNotice,
      dismissPrivateConflict: () => persistence.setPrivateConflictNotice(null),
    },
    undo: {
      pending: persistence.pendingUndo,
      undoing: persistence.undoing,
      execute: persistence.executeSingleEditUndo,
      dismiss: persistence.dismissUndo,
    },
    history: {
      historyEntries: persistence.historyEntries,
      currentPayloadFingerprint: persistence.currentPayloadFingerprint,
      removeHistoryEntry: persistence.removeHistoryEntry,
      clearHistory: () => {
        persistence.clearHistory();
        setConfirmClearHistory(false);
      },
    },
    copyDiff: {
      plan: copyDiffPlan,
      requestCopy: handleRequestCopyToScope,
      cancelCopy: handleCancelCopyToScope,
      confirmCopy: handleConfirmCopyToScope,
    },
    edits: {
      handleVisibilityChange, handleEntryDestinationChange, handleEntryVariantChange, handleResetEntry,
      handleReorder, handleMoveItem, handleCanvasComposerDrop, handleComposerStepOrder, handleComposerSwitchSlot,
      handleLimitChange, handleVariantChange, handleIndentChange, handleResetIndent,
      handleOverviewVisibilityChange, handleOverviewReorder, handleOverviewMoveItem, handleResetRegion, handleCopyToScope,
      handlePrivateVisibilityChange, handlePrivateReorder, handlePrivateMoveItem, handleResetPrivateSavedPrompts,
    },
  };
}

export type WorkbenchController = ReturnType<typeof useWorkbenchController>;
