// @vitest-environment jsdom
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { PublicPlacements } from "../lib/ui-placements-client";
import {
  uIPlacementID,
  uIPlacementManagerID,
  uIPlacementRegionID,
  uIPlacementRevision,
  uIPlacementScope,
  type UIPlacementBucket,
  type UIPlacementIndent,
  type UIPlacementIndentChoices,
} from "../lib/ui-placements-wire";

const state = vi.hoisted(() => ({
  placements: undefined as PublicPlacements | undefined,
  narrow: false,
  assistant: undefined as Record<string, unknown> | undefined,
  sessions: undefined as Record<string, unknown[]> | undefined,
  features: [] as string[],
  directionTree: null as DirectionTree | null,
}));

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
  globalThis.ResizeObserver ??= class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
});

vi.mock("../lib/ui-placements-client", async (original) => ({
  ...(await original<typeof import("../lib/ui-placements-client")>()),
  usePublicUIPlacements: () => state.placements,
  publicPlacementsSnapshot: () => state.placements,
}));

vi.mock("../lib/viewport", async (original) => ({
  ...(await original<typeof import("../lib/viewport")>()),
  useMedia: (query: string) => (query === "(display-mode: standalone)" ? false : state.narrow),
}));

vi.mock("../lib/direction-tree", async (original) => ({
  ...(await original<typeof import("../lib/direction-tree")>()),
  useDirectionTree: () => state.directionTree,
}));

vi.mock("../lib/store", async (original) => {
  const real = await original<typeof import("../lib/store")>();
  return {
    ...real,
    useStore: <T,>(sel: (s: ReturnType<typeof real.getState>) => T) =>
      real.useStore((s) =>
        sel({
          ...s,
          loaded: true,
          features: state.features,
          sessions: (state.sessions ?? s.sessions) as never,
          assistant: (state.assistant ?? s.assistant) as never,
        }),
      ),
  };
});

import { initI18n } from "../i18n";
import { normalizeTree, type DirectionTree } from "../lib/direction-tree";
import { Sidebar } from "./shell/navigation/Sidebar";
import { SidebarDerived } from "./shell/navigation/SidebarDerived";
import {
  DEFAULT_SIDEBAR_CONVERSATION_INDENT,
  NAV_CONVERSATION_DIRECTION_TODOS,
  NAV_CONVERSATION_RECENT_SECTION,
  NAV_CONVERSATION_VIEW_ALL,
  SIDEBAR_CONVERSATIONS_REGION,
  projectSidebarConversations,
  sidebarConversationsPlacementBinding,
} from "./sidebar-placements";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const CONV_REGION = uIPlacementRegionID(SIDEBAR_CONVERSATIONS_REGION);
const GLOBAL = uIPlacementScope("global");
const WEB_REGULAR = uIPlacementScope("web:regular");
const WEB_COMPACT = uIPlacementScope("web:compact");

function indentChoices(scope: "web:regular" | "web:compact"): UIPlacementIndentChoices {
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

function makePlacements(overrides: UIPlacementBucket[] = [], choices?: UIPlacementIndentChoices[]): PublicPlacements {
  const entries = Object.keys(sidebarConversationsPlacementBinding.entries).map((id) => ({
    id: uIPlacementID(id),
    visibility: "pinned" as const,
    binding: { hosts: ["web"] },
  }));
  const baseBucket: UIPlacementBucket = { scope: GLOBAL, region_id: CONV_REGION, limit: 5, entries };
  return {
    layout: {
      owner: { kind: "hub_public", hub_scope: "test", manager_id: uIPlacementManagerID("owner") },
      revision: uIPlacementRevision("rev-1"),
      baseline: [baseBucket],
      overrides,
    },
    recommendation: {
      digest: "digest-indent",
      baseline: [baseBucket],
      indent_choices: choices ?? [indentChoices("web:regular"), indentChoices("web:compact")],
    },
  };
}

describe("projectSidebarConversations scoped indentation (#28869 Phase 13-3B)", () => {
  it("returns default 0u / 0u / disclosure when placements or indent override are absent", () => {
    expect(projectSidebarConversations(undefined, "regular").indent).toBe(DEFAULT_SIDEBAR_CONVERSATION_INDENT);
    const snap = makePlacements();
    expect(projectSidebarConversations(snap, "regular").indent).toEqual({
      heading_units: 0,
      row_units: 0,
      anchor: "disclosure",
    });
  });

  it("preserves explicit zeroes, clamps out-of-range values, and isolates regular vs compact scopes", () => {
    const snap = makePlacements([
      {
        scope: WEB_REGULAR,
        region_id: CONV_REGION,
        indent: { heading_units: 0, row_units: 4, anchor: "dot" },
      },
      {
        scope: WEB_COMPACT,
        region_id: CONV_REGION,
        indent: { heading_units: 9, row_units: -2, anchor: "unknown" as UIPlacementIndent["anchor"] },
      },
    ]);

    expect(projectSidebarConversations(snap, "regular").indent).toEqual({
      heading_units: 0,
      row_units: 4,
      anchor: "dot",
    });
    expect(projectSidebarConversations(snap, "compact").indent).toEqual({
      heading_units: 4,
      row_units: 0,
      anchor: "disclosure",
    });
  });

  it("merges inherited form-factor/global indent fields independently", () => {
    const snap = makePlacements([
      { scope: GLOBAL, region_id: CONV_REGION, indent: { heading_units: 2, anchor: "dot" } },
      { scope: WEB_REGULAR, region_id: CONV_REGION, indent: { row_units: 5 } },
    ]);

    expect(projectSidebarConversations(snap, "regular").indent).toEqual({
      heading_units: 2,
      row_units: 5,
      anchor: "dot",
    });
    expect(projectSidebarConversations(snap, "compact").indent).toEqual({
      heading_units: 2,
      row_units: 0,
      anchor: "dot",
    });
  });
});

describe("Sidebar real conversation indent grid DOM & CSS contract", () => {
  let host: HTMLDivElement;
  let root: Root;

  beforeAll(async () => {
    await initI18n("en");
  });

  beforeEach(() => {
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
    state.narrow = false;
    state.features = [];
    state.placements = undefined;
    state.assistant = {
      machine_id: "m1",
      main: "main-chat",
      leaders: ["dir-1", "dir-plain"],
      conversations: [
        { machine_id: "m1", session_id: "main-chat", title: "Main", status: "idle", state: "idle", assistant: true, updated_at: "2026-12-13T10:00:00Z" },
        { machine_id: "m1", session_id: "dir-1", title: "Direction With Tasks", status: "idle", state: "idle", assistant: true, updated_at: "2026-12-13T09:50:00Z" },
        { machine_id: "m1", session_id: "dir-plain", title: "Pinned Plain Chat", status: "idle", state: "idle", assistant: true, updated_at: "2026-12-13T09:40:00Z" },
        { machine_id: "m1", session_id: "wait-1", title: "Waiting Chat", status: "needs_you", state: "needs_you", pending_interactions: 1, assistant: true, updated_at: "2026-12-13T09:30:00Z" },
        { machine_id: "m1", session_id: "rec-1", title: "Recent Chat", status: "idle", state: "idle", assistant: true, updated_at: "2026-12-13T09:20:00Z" },
      ],
    };
    state.sessions = { m1: [] };
    state.directionTree = normalizeTree({
      directions: [
        {
          id: "dir-1",
          name: "Direction With Tasks",
          tasks: [{ id: "t1", title: "Task 1", state: "working" }],
        },
      ],
    });
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    state.directionTree = null;
  });

  it("applies default 0u / 0u / disclosure CSS variables and preserves .sidebar-indent containers", () => {
    state.placements = makePlacements();
    act(() => {
      root.render(<Sidebar route={{ name: "persona" }} onSearch={() => {}} onNewAgent={() => {}} />);
    });

    const container = host.querySelector<HTMLElement>("[data-conv-indent]")!;
    expect(container).not.toBeNull();
    expect(container.dataset.convIndent).toBe("disclosure");
    expect(container.style.getPropertyValue("--conv-heading-u")).toBe("0");
    expect(container.style.getPropertyValue("--conv-row-u")).toBe("0");
    expect(container.classList.contains("sidebar-indent")).toBe(true);
    expect(container.querySelectorAll("[data-conv-heading]").length).toBeGreaterThanOrEqual(3);
    expect(container.querySelectorAll("[data-conv-rows]").length).toBeGreaterThanOrEqual(3);
  });

  it("wires dot anchor, leading disclosure markers, hidden direction todos, and compact scope independently", () => {
    state.placements = makePlacements([
      {
        scope: WEB_REGULAR,
        region_id: CONV_REGION,
        indent: { heading_units: 2, row_units: 4, anchor: "dot" },
      },
      {
        scope: WEB_COMPACT,
        region_id: CONV_REGION,
        indent: { heading_units: 1, row_units: 3, anchor: "disclosure" },
      },
    ]);

    act(() => {
      root.render(<Sidebar route={{ name: "persona" }} onSearch={() => {}} onNewAgent={() => {}} />);
    });

    const desktopContainer = host.querySelector<HTMLElement>("[data-conv-indent]")!;
    expect(desktopContainer.dataset.convIndent).toBe("dot");
    expect(desktopContainer.style.getPropertyValue("--conv-heading-u")).toBe("2");
    expect(desktopContainer.style.getPropertyValue("--conv-row-u")).toBe("4");

    // Direction with tasks has disclosure -> [data-conv-leading]; plain pinned/waiting/recent rows do not.
    const dirWithTasks = host.querySelector<HTMLElement>('[data-row-key="j:dir-1"]')!;
    const dirPlain = host.querySelector<HTMLElement>('[data-row-key="j:dir-plain"]')!;
    const recentRow = host.querySelector<HTMLElement>('[data-row-key="j:rec-1"]')!;
    expect(dirWithTasks.hasAttribute("data-conv-leading")).toBe(true);
    expect(dirWithTasks.classList.contains("w-full")).toBe(false);
    expect(dirPlain.hasAttribute("data-conv-leading")).toBe(false);
    expect(dirPlain.classList.contains("w-full")).toBe(true);
    expect(recentRow.hasAttribute("data-conv-leading")).toBe(false);

    // Hiding direction todos removes [data-conv-leading] so its dot still shares the exact baseline.
    state.placements = makePlacements([
      {
        scope: WEB_REGULAR,
        region_id: CONV_REGION,
        indent: { heading_units: 2, row_units: 4, anchor: "dot" },
        entries: [{ id: uIPlacementID(NAV_CONVERSATION_DIRECTION_TODOS), visibility: "hidden" }],
      },
    ]);
    act(() => {
      root.render(<Sidebar route={{ name: "persona" }} onSearch={() => {}} onNewAgent={() => {}} />);
    });
    expect(host.querySelector<HTMLElement>('[data-row-key="j:dir-1"]')!.hasAttribute("data-conv-leading")).toBe(false);

    // Narrow mobile drawer reads web:compact scope independently.
    state.narrow = true;
    state.placements = makePlacements([
      { scope: WEB_REGULAR, region_id: CONV_REGION, indent: { heading_units: 2, row_units: 4, anchor: "dot" } },
      { scope: WEB_COMPACT, region_id: CONV_REGION, indent: { heading_units: 1, row_units: 3, anchor: "disclosure" } },
    ]);
    act(() => {
      root.render(<Sidebar route={{ name: "persona" }} onSearch={() => {}} onNewAgent={() => {}} />);
    });
    const compactContainer = host.querySelector<HTMLElement>("[data-conv-indent]")!;
    expect(compactContainer.dataset.convIndent).toBe("disclosure");
    expect(compactContainer.style.getPropertyValue("--conv-heading-u")).toBe("1");
    expect(compactContainer.style.getPropertyValue("--conv-row-u")).toBe("3");
  });

  it("keeps the View all chats footer inside [data-conv-rows] when Recent is hidden or empty", () => {
    // Case 1: Recent section hidden while View all remains visible.
    state.placements = makePlacements([
      {
        scope: WEB_REGULAR,
        region_id: CONV_REGION,
        indent: { heading_units: 2, row_units: 4, anchor: "dot" },
        entries: [{ id: uIPlacementID(NAV_CONVERSATION_RECENT_SECTION), visibility: "hidden" }],
      },
    ]);
    act(() => {
      root.render(<Sidebar route={{ name: "persona" }} onSearch={() => {}} onNewAgent={() => {}} />);
    });
    const hiddenRecentFooter = host.querySelector<HTMLElement>(`[data-ui-placement="${NAV_CONVERSATION_VIEW_ALL}"]`);
    expect(hiddenRecentFooter).not.toBeNull();
    expect(hiddenRecentFooter!.closest("[data-conv-rows]")).not.toBeNull();

    // Case 2: Recent section visible with zero recent chats and Pinned direction shown.
    state.assistant = {
      machine_id: "m1",
      main: "main-chat",
      leaders: ["dir-1"],
      conversations: [
        { machine_id: "m1", session_id: "main-chat", title: "Main", status: "idle", state: "idle", assistant: true, updated_at: "2026-12-13T10:00:00Z" },
        { machine_id: "m1", session_id: "dir-1", title: "Direction With Tasks", status: "idle", state: "idle", assistant: true, updated_at: "2026-12-13T09:50:00Z" },
      ],
    };
    state.placements = makePlacements([
      {
        scope: WEB_REGULAR,
        region_id: CONV_REGION,
        indent: { heading_units: 2, row_units: 4, anchor: "dot" },
      },
    ]);
    act(() => {
      root.render(<Sidebar route={{ name: "persona" }} onSearch={() => {}} onNewAgent={() => {}} />);
    });
    const emptyRecentFooter = host.querySelector<HTMLElement>(`[data-ui-placement="${NAV_CONVERSATION_VIEW_ALL}"]`);
    expect(emptyRecentFooter).not.toBeNull();
    expect(emptyRecentFooter!.closest("[data-conv-rows]")).not.toBeNull();
  });

  it("keeps [data-conv-leading] free of w-full across 0u-8u in both disclosure and dot modes", () => {
    for (const anchor of ["disclosure", "dot"] as const) {
      for (const rowUnits of [0, 3, 4, 6, 8]) {
        state.placements = makePlacements([
          {
            scope: WEB_REGULAR,
            region_id: CONV_REGION,
            indent: { heading_units: 2, row_units: rowUnits, anchor },
          },
        ]);
        act(() => {
          root.render(<Sidebar route={{ name: "persona" }} onSearch={() => {}} onNewAgent={() => {}} />);
        });
        const container = host.querySelector<HTMLElement>("[data-conv-indent]")!;
        expect(container.dataset.convIndent).toBe(anchor);
        expect(container.style.getPropertyValue("--conv-row-u")).toBe(String(rowUnits));
        const leadingRows = [...container.querySelectorAll<HTMLElement>("[data-conv-leading]")];
        expect(leadingRows.length).toBeGreaterThan(0);
        for (const row of leadingRows) {
          expect(row.classList.contains("w-full")).toBe(false);
        }
      }
    }
  });

  it("wires data-conv-indent, CSS variables, and recent data-conv-rows in SidebarDerived (Labs)", () => {
    localStorage.setItem("persona.sidebarPrimaryTab", "chats");
    state.placements = makePlacements([
      {
        scope: WEB_REGULAR,
        region_id: CONV_REGION,
        indent: { heading_units: 2, row_units: 4, anchor: "dot" },
      },
    ]);
    act(() => {
      root.render(<SidebarDerived route={{ name: "persona" }} onSearch={() => {}} onNewAgent={() => {}} />);
    });

    const panel = host.querySelector<HTMLElement>("[data-sidebar-chats-panel]")!;
    expect(panel).not.toBeNull();
    const container = panel.querySelector<HTMLElement>("[data-conv-indent]")!;
    expect(container).not.toBeNull();
    expect(container.dataset.convIndent).toBe("dot");
    expect(container.style.getPropertyValue("--conv-heading-u")).toBe("2");
    expect(container.style.getPropertyValue("--conv-row-u")).toBe("4");
    // Preserve GROUP_FILL's padding by keeping data-conv-indent on the inner wrapper.
    expect(container.classList.contains("p-1")).toBe(false);

    const recentSection = container.querySelector<HTMLElement>(
      `[data-ui-placement="${NAV_CONVERSATION_RECENT_SECTION}"]`,
    )!;
    expect(recentSection).not.toBeNull();
    expect(recentSection.querySelector("[data-conv-rows]")).not.toBeNull();

    const dirWithTasks = container.querySelector<HTMLElement>('[data-row-key="j:dir-1"]')!;
    expect(dirWithTasks.hasAttribute("data-conv-leading")).toBe(true);
    expect(dirWithTasks.classList.contains("w-full")).toBe(false);

    // Flat recent-only list with custom indent also mounts [data-conv-indent] and [data-conv-rows].
    state.assistant = {
      machine_id: "m1",
      main: "main-chat",
      leaders: [],
      conversations: [
        { machine_id: "m1", session_id: "main-chat", title: "Main", status: "idle", state: "idle", assistant: true, updated_at: "2026-12-13T10:00:00Z" },
        { machine_id: "m1", session_id: "rec-1", title: "Recent Chat", status: "idle", state: "idle", assistant: true, updated_at: "2026-12-13T09:20:00Z" },
      ],
    };
    act(() => {
      root.render(<SidebarDerived route={{ name: "persona" }} onSearch={() => {}} onNewAgent={() => {}} />);
    });
    const flatContainer = host.querySelector<HTMLElement>("[data-sidebar-chats-panel] [data-conv-indent]")!;
    expect(flatContainer).not.toBeNull();
    expect(flatContainer.dataset.convIndent).toBe("dot");
    expect(flatContainer.style.getPropertyValue("--conv-row-u")).toBe("4");
    const flatRecent = flatContainer.querySelector<HTMLElement>(
      `[data-ui-placement="${NAV_CONVERSATION_RECENT_SECTION}"]`,
    )!;
    expect(flatRecent.hasAttribute("data-conv-rows")).toBe(true);
    localStorage.clear();
  });

  it("defines --space-indent-unit: 4px, anchors --sidebar-indent to 3u, and clamps dot anchor safely in styles.css", () => {
    const css = readFileSync(resolve(__dirname, "../styles.css"), "utf8");
    expect(css).toContain("--space-indent-unit: 4px;");
    expect(css).toContain("--sidebar-indent: calc(var(--space-indent-unit) * 3);");
    expect(css).toContain('[data-conv-rows] { padding-inline-start: var(--conv-row-indent, 0px); }');
    expect(css).toContain('[data-conv-indent="dot"] { --conv-row-indent: max(var(--sidebar-indent), calc(var(--space-indent-unit) * var(--conv-row-u, 0))); }');
    expect(css).toContain('[data-conv-indent="dot"] [data-conv-leading] { width: auto; margin-inline-start: calc(var(--sidebar-indent) * -1); }');
    expect(css).toContain('[data-conv-indent="dot"] .sidebar-conversation-children');
  });
});
