// @vitest-environment jsdom
// Tests for #28869 Phase 13-3B Studio indentation model, history v2, undo, cross-scope copy,
// RegionEditorBody / RegionQuickPopover controls, and 1:1 PreviewSidebar live updates.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener() {},
    removeEventListener() {},
    addListener() {},
    removeListener() {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
});

import { initI18n } from "../../../i18n";
import { loadPages } from "../../../lib/lazy-page";
import * as client from "../../../lib/ui-placements-client";
import {
  uIPlacementID,
  uIPlacementManagerID,
  uIPlacementRegionID,
  uIPlacementRevision,
  uIPlacementScope,
  type UIPlacementBucket,
  type UIPlacementIndentChoices,
} from "../../../lib/ui-placements-wire";
import {
  SIDEBAR_CONVERSATIONS_REGION,
  sidebarConversationsPlacementBinding,
} from "../../sidebar-placements";
import { InterfaceLayoutPage } from "../InterfaceLayoutPage";
import {
  buildRollbackOps,
  buildSingleEditUndo,
  captureLayoutHistoryPayload,
  fingerprintLayoutPayload,
  layoutHistoryStore,
} from "../interface-layout-history";
import {
  applyOptimisticPlacementEdits,
  buildResetIndentOps,
  buildResetRegionOps,
  resolveWorkbenchRegion,
} from "../interface-layout-model";
import { WORKBENCH_REGIONS } from "../interface-layout-catalog";
import { createWorkbenchProjection, withNavigationPreferences } from "./projection";
import { planCopyScopeDiff } from "./scope-diff";
import { extractLeafChangesFromOps } from "./useWorkbenchPersistence";
import { PreviewSidebar } from "./preview/PreviewSidebar";

vi.mock("../interface-layout-history", async (importOriginal) => {
  const history = await importOriginal<typeof import("../interface-layout-history")>();
  return { ...history, layoutHistoryStore: history.createLayoutHistoryStore({ storage: null }) };
});

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const CONV_REGION = uIPlacementRegionID(SIDEBAR_CONVERSATIONS_REGION);
const GLOBAL = uIPlacementScope("global");
const WEB_REGULAR = uIPlacementScope("web:regular");
const WEB_COMPACT = uIPlacementScope("web:compact");
const IOS_COMPACT = uIPlacementScope("ios:compact");

function convIndentChoice(scope: "web:regular" | "web:compact"): UIPlacementIndentChoices {
  return {
    scope: uIPlacementScope(scope),
    region_id: CONV_REGION,
    min_heading_units: 0,
    max_heading_units: 4,
    default_heading_units: 3,
    min_row_units: 0,
    max_row_units: 8,
    default_row_units: 6,
    anchors: ["disclosure", "dot"],
    default_anchor: "disclosure",
  };
}

function makeStudioIndentSnapshot(overrides: UIPlacementBucket[] = []): client.PublicPlacements {
  const entries = Object.keys(sidebarConversationsPlacementBinding.entries).map((id) => ({
    id: uIPlacementID(id),
    visibility: "pinned" as const,
    binding: { hosts: ["web", "ios"] },
  }));
  const baseBucket: UIPlacementBucket = {
    scope: GLOBAL,
    region_id: CONV_REGION,
    limit: 5,
    entries,
  };
  return {
    layout: {
      owner: { kind: "hub_public", hub_scope: "test", manager_id: uIPlacementManagerID("owner") },
      revision: uIPlacementRevision("rev-indent-1"),
      baseline: [baseBucket],
      overrides,
    },
    recommendation: {
      digest: "digest-indent",
      baseline: [baseBucket],
      indent_choices: [convIndentChoice("web:regular"), convIndentChoice("web:compact")],
    },
  };
}

describe("Studio indentation model, history v2, undo & cross-scope diff", () => {
  const convRegionDef = WORKBENCH_REGIONS.find((r) => r.id === SIDEBAR_CONVERSATIONS_REGION)!;

  it("resolves indentChoices & indent only for declared scopes and handles optimistic set_indent / clear_override", () => {
    const snap = makeStudioIndentSnapshot([
      { scope: WEB_REGULAR, region_id: CONV_REGION, indent: { heading_units: 0, row_units: 4, anchor: "dot" } },
    ]);

    const reg = resolveWorkbenchRegion(convRegionDef, snap, WEB_REGULAR, "regular");
    expect(reg.indentChoices?.max_row_units).toBe(8);
    expect(reg.indent).toEqual({ heading_units: 0, row_units: 4, anchor: "dot" });
    expect(reg.indentOverridden).toBe(true);
    expect(reg.modified).toBe(true);

    // Global scope does not declare indent_choices -> undefined.
    const glob = resolveWorkbenchRegion(convRegionDef, snap, GLOBAL, "regular");
    expect(glob.indentChoices).toBeUndefined();
    expect(glob.indent).toBeUndefined();
    expect(glob.indentOverridden).toBe(false);

    // Partitioned workbench projection preserves indent_choices identically.
    const projected = createWorkbenchProjection(snap)(WEB_REGULAR, "regular");
    const projectedConv = projected.find((r) => r.region.id === SIDEBAR_CONVERSATIONS_REGION)!;
    expect(projectedConv.indent).toEqual({ heading_units: 0, row_units: 4, anchor: "dot" });
    expect(projectedConv.indentChoices).toEqual(convIndentChoice("web:regular"));

    // Optimistic set_indent & clear_override(indent)
    const afterSet = applyOptimisticPlacementEdits(snap, WEB_REGULAR, [
      { op: "set_indent", target: { region_id: CONV_REGION }, indent: { heading_units: 2 } },
    ]);
    expect(resolveWorkbenchRegion(convRegionDef, afterSet, WEB_REGULAR, "regular").indent).toEqual({
      heading_units: 2,
      row_units: 4,
      anchor: "dot",
    });

    const resetOps = buildResetIndentOps(CONV_REGION, afterSet, WEB_REGULAR);
    expect(resetOps).toEqual([{ op: "clear_override", target: { region_id: CONV_REGION }, leaf: "indent" }]);
    const afterReset = applyOptimisticPlacementEdits(afterSet, WEB_REGULAR, resetOps);
    expect(resolveWorkbenchRegion(convRegionDef, afterReset, WEB_REGULAR, "regular").indent).toEqual({
      heading_units: 0,
      row_units: 0,
      anchor: "disclosure",
    });
    expect(resolveWorkbenchRegion(convRegionDef, afterReset, WEB_REGULAR, "regular").indentOverridden).toBe(false);

    // buildResetRegionOps also clears indent override.
    const regionResetOps = buildResetRegionOps(CONV_REGION, snap, WEB_REGULAR, new Set());
    expect(regionResetOps).toContainEqual({ op: "clear_override", target: { region_id: CONV_REGION }, leaf: "indent" });
  });

  it("captures indent in History v2, rolls back partial/full changes, and supports single-edit Undo", () => {
    const baseSnap = makeStudioIndentSnapshot();
    const customSnap = makeStudioIndentSnapshot([
      { scope: WEB_REGULAR, region_id: CONV_REGION, indent: { heading_units: 2, row_units: 4, anchor: "dot" } },
    ]);
    const partialSnap = makeStudioIndentSnapshot([
      { scope: WEB_REGULAR, region_id: CONV_REGION, indent: { heading_units: 2 } },
    ]);

    const basePayload = captureLayoutHistoryPayload({
      publicSnapshot: baseSnap,
      privateSnapshot: undefined,
      scope: WEB_REGULAR,
      managerId: "owner",
      sidebarPrefs: { order: [], shown: [], hidden: [] },
      overviewPrefs: [],
    });
    const customPayload = captureLayoutHistoryPayload({
      publicSnapshot: customSnap,
      privateSnapshot: undefined,
      scope: WEB_REGULAR,
      managerId: "owner",
      sidebarPrefs: { order: [], shown: [], hidden: [] },
      overviewPrefs: [],
    });
    const partialPayload = captureLayoutHistoryPayload({
      publicSnapshot: partialSnap,
      privateSnapshot: undefined,
      scope: WEB_REGULAR,
      managerId: "owner",
      sidebarPrefs: { order: [], shown: [], hidden: [] },
      overviewPrefs: [],
    });

    expect(fingerprintLayoutPayload(basePayload)).not.toBe(fingerprintLayoutPayload(customPayload));
    expect(customPayload.publicOverrides[0]?.indent).toEqual({ heading_units: 2, row_units: 4, anchor: "dot" });

    // Rollback from custom -> base clears indent.
    expect(buildRollbackOps(customSnap, WEB_REGULAR, basePayload.publicOverrides)).toEqual([
      { op: "clear_override", target: { region_id: CONV_REGION }, leaf: "indent" },
    ]);

    // Rollback from custom (3 fields) -> partial (1 field) clears removed fields before re-applying.
    expect(buildRollbackOps(customSnap, WEB_REGULAR, partialPayload.publicOverrides)).toEqual([
      { op: "clear_override", target: { region_id: CONV_REGION }, leaf: "indent" },
      { op: "set_indent", target: { region_id: CONV_REGION }, indent: { heading_units: 2 } },
    ]);

    // Single-edit undo: set_indent from clean state -> clear_override(indent)
    const setChanges = extractLeafChangesFromOps(baseSnap, WEB_REGULAR, [
      { op: "set_indent", target: { region_id: CONV_REGION }, indent: { heading_units: 2, row_units: 4, anchor: "dot" } },
    ]);
    expect(buildSingleEditUndo(WEB_REGULAR, { kind: "hub_public", managerId: "owner" }, setChanges).operations).toEqual([
      { op: "clear_override", target: { region_id: CONV_REGION }, leaf: "indent" },
    ]);

    // Single-edit undo: clear_override(indent) from custom state -> set_indent(previous)
    const clearChanges = extractLeafChangesFromOps(customSnap, WEB_REGULAR, [
      { op: "clear_override", target: { region_id: CONV_REGION }, leaf: "indent" },
    ]);
    expect(buildSingleEditUndo(WEB_REGULAR, { kind: "hub_public", managerId: "owner" }, clearChanges).operations).toEqual([
      { op: "set_indent", target: { region_id: CONV_REGION }, indent: { heading_units: 2, row_units: 4, anchor: "dot" } },
    ]);
  });

  it("copies indent across scopes only when target scope also declares indent_choices", () => {
    const snap = makeStudioIndentSnapshot([
      { scope: WEB_REGULAR, region_id: CONV_REGION, indent: { heading_units: 2, row_units: 4, anchor: "dot" } },
      { scope: WEB_COMPACT, region_id: CONV_REGION, indent: { heading_units: 1, row_units: 5, anchor: "disclosure" } },
    ]);
    const resolved = createWorkbenchProjection(snap)(WEB_REGULAR, "regular");

    // web:regular -> web:compact (both declare indent_choices): syncs indent and flags target_customized.
    const toCompact = planCopyScopeDiff(snap, resolved, WEB_REGULAR, WEB_COMPACT);
    expect(toCompact.operations).toContainEqual({
      op: "set_indent",
      target: { region_id: CONV_REGION },
      indent: { heading_units: 2, row_units: 4, anchor: "dot" },
    });
    expect(toCompact.items.syncable.some((item) => item.leaf === "indent")).toBe(true);
    expect(toCompact.items.targetCustomized.some((item) => item.leaf === "indent")).toBe(true);

    // web:regular -> ios:compact (does NOT declare indent_choices): never emits set_indent, marks native_style.
    const toIos = planCopyScopeDiff(snap, resolved, WEB_REGULAR, IOS_COMPACT);
    expect(toIos.operations.some((op) => op.op === "set_indent")).toBe(false);
    expect(toIos.items.nativeStyle.some((item) => item.leaf === "indent")).toBe(true);

    // web:regular -> global (does NOT declare indent_choices): never emits set_indent.
    const toGlobal = planCopyScopeDiff(snap, resolved, WEB_REGULAR, GLOBAL);
    expect(toGlobal.operations.some((op) => op.op === "set_indent")).toBe(false);
    expect(toGlobal.items.nativeStyle.some((item) => item.leaf === "indent")).toBe(true);
  });
});

describe("Studio UI indentation controls & 1:1 PreviewSidebar", () => {
  let host: HTMLDivElement;
  let root: Root;

  beforeAll(async () => {
    await initI18n("en");
    await loadPages();
  }, 60_000);

  beforeEach(() => {
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
    layoutHistoryStore.clearScope(WEB_REGULAR);
    layoutHistoryStore.clearScope(WEB_COMPACT);
  });

  afterEach(() => {
    vi.useRealTimers();
    act(() => root.unmount());
    host.remove();
    vi.restoreAllMocks();
  });

  it("renders 1:1 indent grid in PreviewSidebar with both disclosure and plain pinned rows", () => {
    const snap = makeStudioIndentSnapshot([
      { scope: WEB_REGULAR, region_id: CONV_REGION, indent: { heading_units: 2, row_units: 4, anchor: "dot" } },
    ]);
    const regions = createWorkbenchProjection(snap)(WEB_REGULAR, "regular");
    const { regionsById } = withNavigationPreferences(regions, [], false);

    act(() => {
      root.render(
        <PreviewSidebar
          assistantName="Persona"
          regionsById={regionsById}
          navArrangement={{ top: [], groups: [], more: [], ids: [], keys: [] }}
          activeRegionId={SIDEBAR_CONVERSATIONS_REGION}
          focusedItemId={null}
          showHidden={false}
          onSelectZone={vi.fn()}
          onSelectItem={vi.fn()}
        />,
      );
    });

    const grid = host.querySelector<HTMLElement>("[data-preview-conv-indent]")!;
    expect(grid.dataset.previewConvIndent).toBe("2:4:dot");
    expect(grid.dataset.convIndent).toBe("dot");
    expect(grid.style.getPropertyValue("--conv-heading-u")).toBe("2");
    expect(grid.style.getPropertyValue("--conv-row-u")).toBe("4");

    // Both pinned direction (with >) and pinned plain row (without >) exist side-by-side.
    const pinnedDir = grid.querySelector<HTMLElement>('[data-preview-conv-row="pinned-direction"]')!;
    const pinnedPlain = grid.querySelector<HTMLElement>('[data-preview-conv-row="pinned-plain"]')!;
    const waitingRow = grid.querySelector<HTMLElement>('[data-preview-conv-row="waiting"]')!;
    const recentRow = grid.querySelector<HTMLElement>('[data-preview-conv-row="recent-c1"]')!;
    expect(pinnedDir.hasAttribute("data-conv-leading")).toBe(true);
    expect(pinnedDir.classList.contains("w-full")).toBe(false);
    expect(pinnedPlain.hasAttribute("data-conv-leading")).toBe(false);
    expect(waitingRow.querySelector("[data-preview-conv-dot]")).not.toBeNull();
    expect(recentRow.querySelector("[data-preview-conv-dot]")).not.toBeNull();
  });

  it("debounces rapid stepper clicks, updates preview immediately, resets indent, and hides controls on undeclared scopes", async () => {
    vi.useFakeTimers();
    let currentSnap = makeStudioIndentSnapshot();
    vi.spyOn(client, "usePublicUIPlacements").mockImplementation(() => currentSnap);
    vi.spyOn(client, "usePublicUIPlacementsReadOnly").mockReturnValue(undefined);
    vi.spyOn(client, "usePrivateUIPlacements").mockReturnValue(undefined);
    vi.spyOn(client, "usePrivateUIPlacementsReadOnly").mockReturnValue("unsupported");
    const patchSpy = vi.spyOn(client, "patchPublicUIPlacements").mockImplementation(async ({ operations, scope }) => {
      const targetScope = uIPlacementScope(scope ?? "web:regular");
      currentSnap = applyOptimisticPlacementEdits(currentSnap, targetScope, operations);
      return { status: "saved", revision: uIPlacementRevision("rev-indent-2") };
    });

    await act(async () => {
      root.render(<InterfaceLayoutPage />);
    });

    const indentSection = host.querySelector<HTMLElement>(`[data-testid="uil-indent-${SIDEBAR_CONVERSATIONS_REGION}"]`);
    expect(indentSection).not.toBeNull();
    expect(indentSection!.querySelector("[data-indent-heading-value]")?.textContent).toBe("0u · 0px");
    expect(indentSection!.querySelector("[data-indent-row-value]")?.textContent).toBe("0u · 0px");
    expect(indentSection!.querySelector("[data-indent-reset]")).toBeNull();

    // Rapid clicks: heading 0 -> 1, row 0 -> 1 -> 2, anchor disclosure -> dot
    const headingInc = indentSection!.querySelector<HTMLButtonElement>('[data-indent-heading-step="inc"]')!;
    const rowInc = indentSection!.querySelector<HTMLButtonElement>('[data-indent-row-step="inc"]')!;
    const dotBtn = indentSection!.querySelector<HTMLButtonElement>('[data-indent-anchor="dot"]')!;

    act(() => headingInc.click());
    act(() => rowInc.click());
    act(() => rowInc.click());
    act(() => dotBtn.click());

    // Immediate optimistic update in both controls and PreviewSidebar before debounce fires!
    expect(patchSpy).not.toHaveBeenCalled();
    expect(indentSection!.querySelector("[data-indent-heading-value]")?.textContent).toBe("1u · 4px");
    expect(indentSection!.querySelector("[data-indent-row-value]")?.textContent).toBe("2u · 8px");
    expect(host.querySelector<HTMLElement>("[data-preview-conv-indent]")?.dataset.previewConvIndent).toBe("1:2:dot");
    expect(indentSection!.querySelector("[data-indent-reset]")).not.toBeNull();

    // Flush debounce -> coalesced into ONE atomic set_indent PATCH!
    await act(async () => {
      await vi.advanceTimersByTimeAsync(220);
    });
    expect(patchSpy).toHaveBeenCalledTimes(1);
    expect(patchSpy.mock.calls[0]?.[0].operations).toEqual([
      {
        op: "set_indent",
        target: { region_id: CONV_REGION },
        indent: { heading_units: 1, row_units: 2, anchor: "dot" },
      },
    ]);

    // Click the conversations PreviewZone to verify RegionQuickPopover also renders indent controls
    const convZone = host.querySelector<HTMLElement>(`[data-uil-slot="${SIDEBAR_CONVERSATIONS_REGION}"]`)!;
    act(() => convZone.click());
    const popoverIndent = document.body.querySelector<HTMLElement>('[data-testid="uil-rpop-indent"]');
    expect(popoverIndent).not.toBeNull();
    expect(popoverIndent!.querySelector("[data-rpop-indent-heading-value]")?.textContent).toBe("1u · 4px");
    expect(popoverIndent!.querySelector("[data-rpop-indent-row-value]")?.textContent).toBe("2u · 8px");
    expect(popoverIndent!.querySelector('[data-rpop-indent-anchor="dot"]')?.getAttribute("aria-pressed")).toBe("true");

    // Click local Reset -> sends clear_override(leaf: "indent")
    const resetBtn = host.querySelector<HTMLButtonElement>(`[data-indent-reset="${SIDEBAR_CONVERSATIONS_REGION}"]`)!;
    await act(async () => {
      resetBtn.click();
    });
    expect(patchSpy).toHaveBeenCalledTimes(2);
    expect(patchSpy.mock.calls[1]?.[0].operations).toEqual([
      { op: "clear_override", target: { region_id: CONV_REGION }, leaf: "indent" },
    ]);

    // Switch editing scope to Global (undeclared for indent_choices) -> controls hide cleanly
    const scopeMenuBtn = host.querySelector<HTMLButtonElement>('[data-testid="uil-scope-trigger"]');
    if (scopeMenuBtn) {
      act(() => scopeMenuBtn.click());
      const globalOpt = document.body.querySelector<HTMLButtonElement>('[data-scope-option="global"]');
      if (globalOpt) {
        act(() => globalOpt.click());
        expect(host.querySelector(`[data-testid="uil-indent-${SIDEBAR_CONVERSATIONS_REGION}"]`)).toBeNull();
      }
    }
  });
});
