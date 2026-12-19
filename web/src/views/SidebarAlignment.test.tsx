// @vitest-environment jsdom
// Sidebar alignment and visual polish (#14892):
// 1. The page grid's More (a phone's drawer) hides the visible numeric count while keeping it in its aria-label; a wide
//    screen lists the pages instead, its More a fold of the list titled with no count, and the head's menu holds the
//    pages used now and then.
// 2. The paged session tally row ("N sessions") shares the px-2 horizontal rail with group headers and session rows.
// 3. Group header counts use a 16px right-aligned tabular slot (min-w-4 text-right tabular-nums), matching SourceTag.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
// the screen's width, read through matchMedia (lib/viewport.ts keeps one list per query and reads `matches` each time):
// wide unless a test makes it a phone's
const screen = vi.hoisted(() => ({ narrow: false }));
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ get matches() { return query === "(max-width: 1023px)" && screen.narrow; }, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import { t } from "../i18n";
import { buildMachineTree } from "../lib/herdr-tree";
import { setSidebarCollapsed } from "../lib/layout";
import { resetSidebarPrefs, setPageShown } from "../lib/sidebar-pages";
import { connect, reset } from "../lib/store";
import type { Machine, Session } from "../lib/types";
import { Sidebar } from "./shell/navigation/Sidebar";
import { SessionRow, SidebarFooterLink } from "./shell/navigation/SidebarRows";
import { GroupCount } from "./SidebarSection";
import { MachineSection, SessionTally } from "./SidebarTree";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

class FakeSocket {
  static all: FakeSocket[] = [];
  readyState = 0;
  onopen: (() => void) | null = null;
  onmessage: ((ev: { data: string }) => void) | null = null;
  constructor() { FakeSocket.all.push(this); }
  send() {}
  close() { this.readyState = 3; }
  open() { this.readyState = 1; this.onopen?.(); }
  push(msg: Record<string, unknown>) { this.onmessage?.({ data: JSON.stringify(msg) }); }
}

const json = (body: unknown) => Promise.resolve(new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } }));
const classes = (el: Element | null | undefined) => el?.className.split(/\s+/) ?? [];
const session = (id: string, extra: Partial<Session> = {}): Session => ({
  machine_id: "m1",
  session_id: id,
  title: `Session ${id}`,
  cwd: "/code/demo",
  status: "idle",
  state: "idle",
  updated_at: "2026-01-01T00:00:00Z",
  ...extra,
});

let host: HTMLDivElement;
let root: Root;
const flush = async () => {
  for (let i = 0; i < 8; i++) await act(async () => { await Promise.resolve(); });
};

beforeEach(() => {
  localStorage.clear();
  reset();
  setSidebarCollapsed(false);
  FakeSocket.all = [];
  vi.stubGlobal("WebSocket", FakeSocket);
  vi.stubGlobal("fetch", vi.fn(() => json({})));
  history.replaceState(null, "", "/");
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  screen.narrow = false;
  act(() => root.unmount());
  host.remove();
  reset();
  resetSidebarPrefs();
  vi.unstubAllGlobals();
});

describe("sidebar alignment (#14892)", () => {
  it("keeps the drawer's page grid's More free of a visible count while its aria-label says how many it holds, and the list's More too", async () => {
    // put away four pages: two of the daily ones and two of those used now and then
    setPageShown("inbox", false);
    setPageShown("todos", false);
    setPageShown("kb", false);
    setPageShown("routines", false);
    // a phone's drawer: the pages are a grid of icons
    screen.narrow = true;
    act(() => root.render(<Sidebar route={{ name: "home" }} onSearch={() => {}} onNewAgent={() => {}} />));
    await flush();

    const grid = host.querySelector<HTMLElement>(`nav[aria-label="${t("sidebar.pages")}"]`)!;
    expect(grid).not.toBeNull();
    const more = grid.querySelector<HTMLButtonElement>('button[aria-haspopup="menu"]')!;
    expect(more).not.toBeNull();
    expect(more.textContent?.trim()).toBe(t("sidebar.more_pages"));
    expect(more.textContent).not.toMatch(/\d/);
    // inbox + todos (explicitly hidden) and review-center + routines + kb + machines + settings (tucked by default)
    expect(more.getAttribute("aria-label")).toBe(t("sidebar.more_pages_count", { count: 7 }));
    expect(more.querySelectorAll("svg").length).toBe(1);
    expect(grid.querySelector('a[href="/inbox"]')).toBeNull();
    expect(grid.querySelector('a[href="/todos"]')).toBeNull();
    // it opens a menu of what it holds
    act(() => more.click());
    expect(more.getAttribute("aria-expanded")).toBe("true");
    const items = [...document.querySelectorAll('[role="menu"] [role="menuitem"]')].map((el) => el.textContent);
    expect(items).toEqual(expect.arrayContaining([t("sidebar.nav_inbox"), t("sidebar.nav_todos"), t("review-sharing.nav_title"), t("sidebar.nav_kb"), t("sidebar.nav_routines"), t("sidebar.nav_machines"), t("sidebar.nav_settings")]));
    act(() => void window.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })));
    await flush();

    // a wide screen: the list's More heading is its title alone, its pages under it
    screen.narrow = false;
    act(() => root.render(<Sidebar route={{ name: "home" }} onSearch={() => {}} onNewAgent={() => {}} />));
    await flush();
    expect(host.querySelector(`nav[aria-label="${t("sidebar.pages")}"]`)).toBeNull();
    const heading = host.querySelector<HTMLButtonElement>('[data-page-list] [data-page-group="more"] > button[aria-expanded]')!;
    expect(heading.textContent?.trim()).toBe(t("sidebar.more_pages"));
    expect(heading.textContent).not.toMatch(/\d/);
    act(() => heading.click());
    const rows = [...host.querySelectorAll('[data-page-group="more"] a')].map((a) => a.textContent?.trim());
    // with the pages used now and then, which wait there until put in the list
    expect(rows).toEqual(expect.arrayContaining([t("sidebar.nav_inbox"), t("sidebar.nav_todos"), t("sidebar.nav_kb"), t("sidebar.nav_settings")]));
  });

  it("aligns the paged session tally row with group headers and session rows via px-2", async () => {
    const agents = [session("a1"), session("a2"), session("a3")];
    vi.stubGlobal("fetch", vi.fn((input: string) => {
      const url = new URL(input, "http://hub.example.com");
      const q = url.searchParams;
      if (url.pathname === "/api/v1/sessions") {
        if (q.has("counts")) return json({ total: 3, state: { idle: 3 }, machine: { m1: 3 }, group: {}, project: {}, revision: "r1" });
        if (q.has("since")) return json({ sessions: [], remove: [], has_more: false, revision: "r1", total: 3 });
        return json({ sessions: agents, remove: [], has_more: false, revision: "r1", total: 3 });
      }
      if (url.pathname === "/api/v1/machines") return json({ machines: [{ id: "m1", name: "Mac", online: true }] });
      if (url.pathname === "/api/v1/pins") return json({ sessions: [], spaces: [] });
      if (url.pathname === "/api/v1/todos") return json({ todos: [] });
      return json({});
    }));

    // By status reads the complete list for AgentView (#16330). By computer still uses the paged list.
    localStorage.setItem("persona.agentGrouping", "machine");
    act(() => {
      connect();
      const socket = FakeSocket.all.at(-1)!;
      socket.open();
      socket.push({ type: "hello", features: ["sessions_list", "sessions_lookup", "sessions_todo", "sessions_agents_only"] });
    });
    await flush();

    act(() => root.render(<Sidebar route={{ name: "home" }} onSearch={() => {}} onNewAgent={() => {}} />));
    await flush();

    const totalEl = host.querySelector<HTMLElement>("[data-session-total]")!;
    expect(totalEl).not.toBeNull();
    expect(totalEl.textContent).toBe(t("paged-agents.count", { count: 3 }));
    expect(classes(totalEl.parentElement)).toEqual(expect.arrayContaining(["-mx-1", "px-2"]));
  });

  it("gives group header counts a 16px right-aligned tabular slot matching trailing row icons", () => {
    const machines: Machine[] = [{ id: "m1", name: "Mac", online: true }];
    const sessions = [
      session("s1", { space_id: "sp1", space_name: "Workspace", slot_id: "tab1", slot_name: "#1", source_kind: "terminal" }),
      session("s2", { space_id: "sp1", space_name: "Workspace", slot_id: "tab2", slot_name: "#2", source_kind: "terminal" }),
    ];
    const [tree] = buildMachineTree(machines, sessions);
    const noop = () => {};

    act(() => root.render(
      <>
        <GroupCount n={2} label={t("sidebar.agent_count", { count: 2 })} />
        <SessionTally sessions={sessions} folded={false} />
        <MachineSection m={tree!} machines={machines} reg={() => noop} hover={noop} activeKey="" go={() => noop} mutes={{ spaces: [], sessions: [] }} onSpaceMenu={noop} onRowMenu={noop} onNodeMenu={noop} />
      </>,
    ));

    const counts = [...host.querySelectorAll<HTMLElement>("span.tabular-nums")].filter((el) => el.getAttribute("title")?.includes("2"));
    expect(counts.length).toBeGreaterThanOrEqual(3);
    for (const el of counts) {
      expect(classes(el)).toEqual(expect.arrayContaining(["inline-block", "min-w-4", "text-right", "tabular-nums"]));
    }
  });

  it("aligns branch-scoped footer links with TreeBranch while keeping Recent's View all chats on px-2 (#24436)", () => {
    act(() => root.render(
      <>
        <SidebarFooterLink href="/history" label={t("sidebar.view_all_chats")} />
        <SidebarFooterLink href="/todos?direction=lead-a" align="branch" label={t("external-sources.direction_details")} />
      </>,
    ));

    const recentFooter = host.querySelector<HTMLAnchorElement>('a[href="/history"]');
    const directionFooter = host.querySelector<HTMLAnchorElement>('a[href="/todos?direction=lead-a"]');
    expect(classes(recentFooter)).toContain("px-2");
    expect(classes(recentFooter)).not.toContain("sidebar-branch-start");
    expect(classes(directionFooter)).toEqual(expect.arrayContaining(["sidebar-branch-start", "pr-2"]));
    expect(classes(directionFooter)).not.toContain("px-2");
  });

  it("places origin marks directly beside the conversation title and keeps timestamps free of fixed flex-basis gaps", () => {
    const noop = () => {};
    const now = new Date().toISOString();
    const forkChat = session("c-fork", { assistant: true, title: "sec Agent", origin: "fork", updated_at: now });
    const plainChat = session("c-plain", { assistant: true, title: "persona", updated_at: now });
    act(() => root.render(
      <>
        <SessionRow s={forkChat} k="c-fork" to={{ name: "persona", sid: "c-fork" }} reg={() => noop} hover={noop} active={false} go={() => noop} showState={false} icon="chat" />
        <SessionRow s={plainChat} k="c-plain" to={{ name: "persona", sid: "c-plain" }} reg={() => noop} hover={noop} active={false} go={() => noop} showState={false} icon="chat" />
      </>,
    ));

    const forkLink = host.querySelector<HTMLAnchorElement>('a[href="/persona/c-fork"]')!;
    const origin = forkLink.querySelector<HTMLElement>("[data-origin-mark]")!;
    expect(origin).not.toBeNull();
    expect(origin.parentElement?.textContent).toContain("sec Agent");
    const times = [...host.querySelectorAll<HTMLElement>("time")];
    expect(times.length).toBe(2);
    for (const timeEl of times) {
      expect(classes(timeEl)).toEqual(expect.arrayContaining(["min-w-6", "shrink-[20]", "truncate"]));
      expect(timeEl.className).not.toMatch(/basis-\[/);
    }
  });
});
