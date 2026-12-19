// The open conversation's row in the sidebar (#2283): marked for assistive tech, its own fill, its actions without hover.
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { t } from "../i18n";
import { Icon } from "../ui/icons";
import type { AgentSession } from "../lib/agents";
import { chooseAgentRowStyle } from "../lib/agents-display";
import { buildTaskChatFallback } from "../lib/conversation-origins";
import type { Session } from "../lib/types";
import { setAgentDetails } from "../lib/context-usage";
import { when } from "../lib/format";
import { stateCount, stateName } from "../lib/state-labels";
import type { RowHoverDetail } from "./SidebarRowHover";
import { AgentRow, PersonaRow, SessionRow } from "./shell/navigation/Sidebar";
import { InSidebarRoot, isSplitStagePath, unreadShown } from "./shell/navigation/SidebarRows";
import { conversationMenuItems } from "./ConversationMenuItems";

// the sidebar's modules read the colour scheme and this browser's settings when they load
vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  const kept = new Map<string, string>();
  g.localStorage = { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => void kept.set(k, v), removeItem: (k: string) => void kept.delete(k) };
});

// the avatar reads the persona store, which has no server snapshot
vi.mock("./assistant/Persona", async (importOriginal) => ({ ...(await importOriginal<typeof import("./assistant/Persona")>()), PersonaAvatar: () => null }));
// a row's hover card reads its details when it opens: the last row drawn keeps its reader here, so a test can say what
// the card would show without a pointer
const hoverCard = vi.hoisted(() => ({ read: undefined as undefined | (() => RowHoverDetail) }));
vi.mock("./SidebarRowHover", async (importOriginal) => {
  const real = await importOriginal<typeof import("./SidebarRowHover")>();
  return { ...real, sidebarRowHover: (read: () => RowHoverDetail) => { hoverCard.read = read; return real.sidebarRowHover(read); } };
});
const hoverTab = () => {
  const detail = hoverCard.read?.();
  return detail && "session" in detail ? detail.tab : undefined;
};

const session: Session = { machine_id: "mac", session_id: "s1", title: "整理文档", cwd: "/code", status: "idle", state: "idle" };
const rowProps = { s: session, k: "s:mac/s1", reg: () => () => {}, hover: () => {}, to: { name: "session", mid: "mac", sid: "s1" } as const, go: () => () => {}, onMenu: () => {} };
const link = (html: string) => html.match(/<a [^>]*>/)![0];
const more = (html: string) => html.match(/<button [^>]*aria-label="Agent 操作"[^>]*>/)![0];

describe("unread shown in sidebar counts", () => {
  const unseen: Session["view"] = { phase: "done", reason: { kind: "unseen" }, rank: 30 };

  it.each<{ name: string; patch: Partial<Session>; counted: boolean }>([
    { name: "an unopened reply", patch: { view: unseen }, counted: true },
    { name: "an unopened question", patch: { view: { phase: "done", reason: { kind: "asks", unseen: true }, rank: 30 } }, counted: true },
    { name: "an opened question", patch: { view: { phase: "done", reason: { kind: "asks" }, rank: 31 } }, counted: false },
    { name: "a just-finished turn", patch: { view: { phase: "done", reason: { kind: "just_finished" }, rank: 32 } }, counted: false },
    { name: "a reply marked seen locally", patch: { view: unseen, locallySeen: true }, counted: false },
    { name: "a usage-limit stop", patch: { state: "unread", view: { phase: "error", reason: { kind: "usage_limit" }, rank: 10 } }, counted: false },
    { name: "a legacy unread reply", patch: { state: "unread", status: "done" }, counted: true },
    { name: "a legacy usage-limit stop", patch: { state: "unread", status: "done", turn_error_kind: "usage_limit", turn_error: "Usage limit reached" }, counted: false },
  ])("checks the unread count for $name", ({ patch, counted }) => {
    expect(unreadShown({ ...session, ...patch })).toBe(counted);
  });
});

describe("an agent's row", () => {
  const waiting: Session = { ...session, status: "done", state: "needs_you", pending_interactions: 2,
    view: { phase: "needs_you", reason: { kind: "cards", n: 2 }, counted: true, rank: 10 } };
  it("is aria-current with the open row's fill when it is open", () => {
    const html = renderToStaticMarkup(<SessionRow {...rowProps} active />);
    expect(link(html)).toContain('aria-current="page"');
    expect(link(html)).toMatch(/class="[^"]*\bbg-hover-2\b/);
  });
  it("keeps the needs-you mark and count beside an unread result", () => {
    const render = (s: Session) => renderToStaticMarkup(<SessionRow {...rowProps} s={s} active={false} />);
    const both = render({ ...waiting, unseen_result: true });
    expect(both).toContain("data-unseen-result");
    expect(both).toContain('data-state="needs_you"');
    expect(both).toMatch(/text-status-needs-ink[^>]*><span aria-hidden="true">2<\/span>/);
    expect(both).toContain(`<span class="sr-only">${stateCount("needs_you", 2)}</span>`);
    expect(render(waiting)).not.toContain("data-unseen-result");
    expect(render({ ...waiting, status: "blocked" })).not.toContain("data-unseen-result");
    expect(render({ ...waiting, unseen_result: true,
      view: { phase: "needs_you", reason: { kind: "cards", n: 2, held: true }, rank: 11 } })).not.toContain("data-unseen-result");
    expect(unreadShown({ ...waiting, unseen_result: true })).toBe(false);
  });

  it.each(["list", "compact", "cards", "avatar"] as const)("keeps the unread result at the trailing count in %s rows", (style) => {
    chooseAgentRowStyle(style);
    try {
      const html = renderToStaticMarkup(<SessionRow {...rowProps} s={{ ...waiting, unseen_result: true }} active={false} />);
      const title = html.indexOf(`>${session.title}</span>`);
      expect(title).toBeGreaterThan(html.indexOf('data-state="needs_you"'));
      const afterTitle = html.slice(title);
      expect(afterTitle).toMatch(/group-hover\/row:mr-7[^>]*><span data-unseen-result/);
      expect(afterTitle.indexOf("text-status-needs-ink")).toBeGreaterThan(afterTitle.indexOf("data-unseen-result"));
    } finally {
      chooseAgentRowStyle("list");
    }
  });

  it("draws an error phase with the error mark, not the Seen dot its activity folds it into (#16873)", () => {
    const mark = (s: Session) => renderToStaticMarkup(<SessionRow {...rowProps} s={s} showState active={false} />).match(/class="status-mark[^"]*"[^>]*data-state="([^"]+)"/)?.[1];
    expect(mark({ ...session, view: { phase: "error", reason: { kind: "start_refused" }, rank: 10 } } as Session)).toBe("error");
    expect(mark({ ...session, view: { phase: "done", reason: { kind: "unseen" }, rank: 30 } } as Session)).toBe("unread");
    expect(mark(session)).toBe("idle");
  });
  it("is neither when it is not", () => {
    const html = renderToStaticMarkup(<SessionRow {...rowProps} active={false} />);
    expect(link(html)).not.toContain("aria-current");
    expect(link(html)).not.toContain("bg-hover-2");
  });
  it("keeps its ⋯ hidden at rest (even when open) and reveals it as an in-place overlay on hover/focus", () => {
    const activeHtml = renderToStaticMarkup(<SessionRow {...rowProps} active />);
    const restingHtml = renderToStaticMarkup(<SessionRow {...rowProps} active={false} />);
    for (const html of [activeHtml, restingHtml]) {
      const overlay = html.match(/<span data-row-more-overlay="true" class="([^"]*)"/)?.[1] ?? "";
      expect(overlay).toContain("absolute");
      expect(overlay).toContain("opacity-0");
      expect(overlay).toContain("group-hover/row:opacity-100");
      expect(overlay).toContain("group-focus-within/row:opacity-100");
      expect(more(html)).toContain("size-6");
      expect(link(html)).not.toContain("pr-8");
    }
    expect(activeHtml).toContain('data-row-active=""');
  });
});

// the row's end is <When> (#23321): its words in an aria-hidden span, the exact time for screen readers after it
const time = (html: string) => html.match(/<time [^>]*><span aria-hidden="true">([^<]*)<\/span>/)?.[1];

describe("where an agent was opened, as a mark at its row's end (#2526)", () => {
  const render = (patch: Partial<Session>, extra = {}) => renderToStaticMarkup(<SessionRow {...rowProps} s={{ ...session, ...patch }} active={false} {...extra} />);
  const mark = (html: string) => html.match(/<span data-source="[^"]*"[^>]*>.*?<\/span>/)?.[0];
  const at = "2026-11-20T08:00:00Z";
  it("draws no mark for a terminal pane, most rows being one: its row ends in when it last moved", () => {
    const html = render({ pane_id: "w1:p1", updated_at: at });
    expect(mark(html)).toBeUndefined();
    expect(html).not.toContain("在标签页中");
    expect(html).not.toMatch(/>终端</);
    expect(time(html)).toBe(when(at));
    expect(html).toMatch(/<time [^>]*>(?:<span[^>]*>[^<]*<\/span>)+<\/time><\/a>/); // the row's last thing
    expect(link(html)).not.toContain(" title=");
  });
  it("draws a desktop app's own chat as a window, in its own color", () => {
    for (const patch of [{ space_kind: "codex_app", source_kind: "codex_history" }, { host: "paseo", source_kind: "runtime", source_instance_id: "paseo" }]) {
      const html = render(patch);
      expect(mark(html)).toMatch(/aria-label="桌面端"/);
      expect(mark(html)).toContain("text-source-desktop");
      expect(mark(html)).not.toContain("m6 9 3 3-3 3M12 15h5");
    }
  });
  it("draws Lark's mark for a Lark group, a link to its topic when it has one", () => {
    expect(mark(render({ pane_id: "botmux:oc_1/t1" }))).toMatch(/^<span data-source="feishu" role="img"[^>]*aria-label="飞书群"/);
    const linked = mark(render({ pane_id: "botmux:oc_1/t1", external_url: "https://example.com/topic" }));
    expect(linked).toMatch(/^<span data-source="feishu" role="link" tabindex="0"[^>]*aria-label="飞书群 · 在飞书中打开该话题"/);
    expect(linked).toContain("<img");
    for (const bad of ["javascript:alert(1)", "http://example.com/topic", "https:/admin", "https://user:pw@evil.example/topic"]) {
      expect(mark(render({ pane_id: "botmux:oc_1/t1", external_url: bad })), bad).toMatch(/^<span data-source="feishu" role="img"/);
    }
  });
  it("ends in one thing: what waits on you when something does, else its Lark mark and when it last moved", () => {
    const lark = { pane_id: "botmux:oc_1/t1", external_url: "https://example.com/topic", updated_at: at };
    // cards waiting on you: their count alone, the mark and the time step back
    const pending = render({ ...lark, pending_interactions: 2 });
    expect(pending).not.toContain("data-row-age");
    expect(mark(pending)).toBeUndefined();
    expect(time(pending)).toBeUndefined();
    expect(pending).toContain("text-status-needs-ink tabular-nums");
    expect(pending).toContain('title="2 个需要你"');
    expect(pending).toContain("<span aria-hidden=\"true\">2</span><span class=\"sr-only\">2 个需要你</span>");
    // a question you have seen and not answered: Awaiting reply in green, no time
    const awaiting = render({ ...lark, view: { phase: "done", reason: { kind: "asks" }, rank: 31 } });
    expect(awaiting).toMatch(new RegExp(`text-green[^"]*">${stateName("awaits_reply")}</span></a>`));
    expect(time(awaiting)).toBeUndefined();
    // nothing waits: the Lark group keeps its mark, a link to its topic, then the time
    expect(render(lark)).toMatch(/data-source="feishu" role="link"[\s\S]*<time [^>]*>(?:<span[^>]*>[^<]+<\/span>)+<\/time><\/a>/);
    expect(render({ pane_id: "w1:p1" })).not.toContain("data-row-age");
  });
  it("draws none for other sources, Persona's conversations and a tab with several panes", () => {
    expect(mark(render({}))).toBeUndefined();
    expect(mark(render({ source_kind: "runtime", source_instance_id: "dsh" }))).toBeUndefined();
    expect(mark(render({ pane_id: "w1:p1", assistant: true }))).toBeUndefined();
    expect(mark(render({ pane_id: "w1:p1" }, { endRoom: true }))).toBeUndefined();
    expect(link(render({ pane_id: "w1:p1" }, { endRoom: true }))).not.toMatch(/\n终端/);
  });
  it("fades out cleanly in place under the hover ⋯ overlay without shifting the row", () => {
    const desktop = { space_kind: "codex_app", source_kind: "codex_history", updated_at: at };
    for (const active of [false, true]) {
      const html = renderToStaticMarkup(<SessionRow {...rowProps} s={{ ...session, ...desktop }} active={active} />);
      expect(mark(html)).toContain("group-hover/row:opacity-0");
      expect(html).toMatch(/<time [^>]*class="[^"]*group-hover\/row:opacity-0/);
      expect(link(html)).not.toContain("pr-8");
    }
  });
  it("tells a desktop window and Lark's mark apart by shape, not colour alone", () => {
    const desktop = mark(render({ space_kind: "codex_app", source_kind: "codex_history" }))!;
    const lark = mark(render({ pane_id: "botmux:oc_1/t1" }))!;
    expect(desktop).toMatch(/<svg[^>]*>.*<path/);
    expect(desktop).not.toContain("<img");
    expect(lark).toContain("<img");
    expect(lark).not.toContain("<svg");
  });
  it("leaves a runtime's name out of the visible tail whether or not it can send", () => {
    const paseo = { host: "paseo", source_kind: "runtime", source_instance_id: "paseo", agent_label: "Paseo" };
    const writable = render({ ...paseo, capabilities: { read: true, send: true } });
    expect(writable).not.toMatch(/>Paseo</);
    expect(render({ ...paseo, capabilities: { read: true, send: false } })).not.toMatch(/>[^<]*Paseo[^<]*</);
  });
  it("gives the title the text column instead of reserving room for source words", () => {
    const html = render({ space_kind: "codex_app", source_kind: "codex_history", agent_name: "Codex App" });
    // the title is what a row is read by: it keeps its minimum width (never squeezed to nothing by the source mark)
    expect(html).toMatch(/<span class="[^"]*flex-1 truncate[^"]*min-w-\(--row-title-min\)[^"]*">整理文档<\/span>/);
    expect(html).not.toMatch(/>[^<]*Codex App[^<]*</);
    expect(html).not.toContain("basis-auto");
    expect(link(html)).not.toContain(" title=");
  });
  it("keeps a Persona title's date, kind and topic, with unread styling", () => {
    const title = "1125 | Design | Sidebar review";
    const html = render({ title, assistant: true, state: "unread", agent_name: "Antigravity", source_kind: "runtime", updated_at: "2026-11-20T08:00:00Z" }, { showState: false, keepTrailing: true });
    expect(html).toMatch(/class="[^"]*font-medium text-ink[^"]*">1125 \| Design \| Sidebar review<\/span>/);
    expect(html).not.toMatch(/>[^<]*Antigravity[^<]*</);
    expect(html).not.toContain("data-row-age");
  });
});

// A narrow sidebar that squeezed the title to nothing (the owner's screenshot, 2026-12-07): a switched-machine capsule
// and a time, both shrink-0, took every pixel of a row whose title was `flex-1 … min-w-0`. The title now keeps a named
// minimum and the secondary items give way first (container queries on the sidebar root).
describe("a row's title keeps its room beside end metadata", () => {
  const render = (extra = {}) => renderToStaticMarkup(<SessionRow {...rowProps} s={{ ...session, updated_at: "2026-12-07T11:06:00Z" }} active={false} onMenu={() => {}} {...extra} />);
  const titleSpan = (html: string) => html.match(/<span class="([^"]*)">整理文档<\/span>/)?.[1] ?? "";
  it("always keeps the named minimum width on the title, never min-w-0", () => {
    const html = render({ hint: "2 need you", hintFull: true, keepTrailing: true });
    expect(titleSpan(html)).toContain("min-w-(--row-title-min)");
    expect(titleSpan(html)).not.toContain("min-w-0");
  });
  it("lets the time give way in a narrow column (container query), after the capsule has", () => {
    const html = render({ hintFull: true, keepTrailing: true });
    const when = html.match(/<time [^>]*class="([^"]*)"/)?.[1] ?? "";
    expect(when).toContain("@max-[250px]:hidden");
  });
  it("lets a chat's time truncate cleanly while keeping min-w-6 clearance for hover ⋯", () => {
    const html = render({ s: { ...session, assistant: true, updated_at: "2026-12-07T11:06:00Z" }, showState: false, keepTrailing: true });
    const when = html.match(/<time [^>]*class="([^"]*)"/)?.[1] ?? "";
    expect(when.split(" ")).toEqual(expect.arrayContaining(["min-w-6", "truncate"]));
    expect(when.split(" ")).not.toContain("shrink-0");
    expect(when).toContain("@max-[250px]:hidden");
  });
  it("lets a source mark give way at the least widths (the switched-machine capsule goes first, from 320px)", () => {
    const html = renderToStaticMarkup(<SessionRow {...rowProps} s={{ ...session, space_kind: "codex_app", source_kind: "codex_history" }} active={false} />);
    expect(html).toMatch(/data-source="desktop"[^>]*class="[^"]*@max-\[264px\]:hidden/);
  });
});

describe("an agent's row with 「Agent 行显示详情」 (#2430)", () => {
  const detailed: Session = { ...session, model: "claude-opus-5-5", context_tokens: 78000, context_window: 200000 };
  const render = (s: Session, extra = {}) => renderToStaticMarkup(<SessionRow {...rowProps} s={s} active={false} {...extra} />);
  afterEach(() => {
    setAgentDetails(false);
  });
  it("is byte for byte the same as before while the setting is off", () => {
    expect(render(detailed)).toBe(render(session)); // the model and context change nothing
    expect(render(detailed)).not.toContain("Opus 5.5");
  });
  it("adds a second line with folder, model and labelled context used when on", () => {
    setAgentDetails(true);
    const html = render(detailed);
    expect(html).toContain("Opus 5.5");
    expect(html).toContain("上下文 39%");
    expect(html).toContain("code");
  });
  it("uses amber caution from 80% context used", () => {
    setAgentDetails(true);
    expect(render({ ...detailed, context_tokens: 170000 })).toContain("text-orange");
    const danger = render({ ...detailed, context_tokens: 185000 });
    expect(danger).toContain("text-orange");
    expect(danger).not.toContain("text-red");
  });
  it("renders the agy context bar and share only with a known window", () => {
    setAgentDetails(true);
    const agy = { ...session, agent: "agy", model: "gemini-4-carbon-high", context_tokens: 262_144 };
    const known = render({ ...agy, context_window: 1_048_576 });
    expect(known).toContain('role="progressbar"');
    expect(known).toContain('aria-valuenow="25"');
    expect(known).toContain(t("context.label", { percent: 25 }));
    const unknown = render({ ...agy, model: "custom", context_window: 0 });
    expect(unknown).not.toMatch(/progressbar|%/);
  });
  it("draws no second line for a session that says nothing, or for a conversation of the assistant", () => {
    setAgentDetails(true);
    const plain = { ...session, cwd: "" };
    expect(render(plain)).not.toContain("flex-col");
    expect(render(detailed, { showState: false })).not.toContain("Opus 5.5");
  });
});

describe("a personal agent's row", () => {
  const s = { id: "a1", title: "周报助手", provider: "lark", unreadCount: 0, rankTimeMs: 0 } as AgentSession;
  const props = { s, reg: () => () => {}, hover: () => {}, go: () => () => {}, pinned: false, onMenu: () => {} };
  const pin = (html: string) => html.match(/<button [^>]*aria-label="置顶"[^>]*>/)![0];
  it("is aria-current with the open row's fill and its pin shown when open", () => {
    const html = renderToStaticMarkup(<AgentRow {...props} active />);
    expect(link(html)).toContain('aria-current="page"');
    expect(link(html)).toMatch(/class="[^"]*\bbg-hover-2\b/);
    expect(pin(html)).toMatch(/class="[^"]*\bopacity-100\b/);
  });
  it("shows its pin on hover only otherwise", () => {
    const html = renderToStaticMarkup(<AgentRow {...props} active={false} />);
    expect(link(html)).not.toContain("aria-current");
    expect(pin(html)).toMatch(/class="[^"]*\bopacity-0\b/);
  });
  it("keeps an unread badge and renders identical resting markup when only activity time changes", () => {
    const read = renderToStaticMarkup(<AgentRow {...props} active={false} />);
    const recent = { ...s, rankTimeMs: Date.now() };
    expect(renderToStaticMarkup(<AgentRow {...props} s={recent} active={false} />)).toBe(read);
    const unread = renderToStaticMarkup(<AgentRow {...props} s={{ ...recent, unreadCount: 3 }} active={false} />);
    expect(unread).toMatch(/font-medium text-ink[^>]*>周报助手<\/span>/);
    expect(unread).toMatch(/bg-field[^>]*text-ink-2[^>]*>3</);
    expect(unread).toMatch(/tabular-nums[^>]*>3<\/span>/);
  });
});

describe("Persona's main row", () => {
  const main: Session = { machine_id: "hub", session_id: "main", title: "Persona", cwd: "/", status: "idle", state: "idle", assistant: true };
  const props = { go: () => () => {}, main };
  it("is the home symbol at the sidebar's head, named Main chat, without words, the assistant's name or face", () => {
    const html = renderToStaticMarkup(<PersonaRow {...props} active />);
    const home = renderToStaticMarkup(<Icon name="home" size={16} stroke={1.8} />);
    expect(html).toContain(home);
    expect(link(html)).toContain('aria-current="page"');
    expect(link(html)).toContain(`aria-label="${t("sidebar.main_chat")}"`);
    expect(link(html)).toContain(`title="${t("sidebar.main_chat")}"`);
    expect(link(html)).toContain(`aria-description="${t("sidebar.persona_main")}"`);
    // a ⌘-click, a middle click or a new tab opens the main chat, not the Start page (`/`)
    expect(link(html)).toContain('href="/persona"');
    // an icon: nothing written beside it, so neither the name "Persona" nor a face
    expect(html.replace(/<[^>]+>/g, "")).toBe("");
    expect(html).not.toContain("<img");
  });
  it("carries its waiting count as a badge on the icon and in its name", () => {
    const html = renderToStaticMarkup(<PersonaRow {...props} active={false} waiting={2} />);
    expect(link(html)).toContain(`aria-label="${t("sidebar.main_waiting_badge_title", { count: 2 })}"`);
    expect(link(html)).toContain('data-main-waiting="2"');
    expect(html).toContain('data-main-compact-badge="true" aria-hidden="true"');
    expect(html).toContain(">2</span>");
  });
  it.each([true, false])("keeps the direct waiting badge and describes its unread result (row: %s)", (row) => {
    const main: Session = { ...session, assistant: true, status: "done", state: "needs_you", unseen_result: true };
    const html = renderToStaticMarkup(<PersonaRow {...props} main={main} row={row} active={false} waiting={2} />);
    expect(link(html)).toContain('data-main-waiting="2"');
    const waitingLabel = t("sidebar.main_waiting_badge_title", { count: 2 });
    expect(link(html)).toContain(`aria-label="${waitingLabel}"`);
    expect(link(html)).toContain(`title="${waitingLabel}"`);
    expect(link(html)).toContain(t("sidebar.unseen_result"));
    expect(html).toContain("data-unseen-result");
  });
  it("has no ⋯ of its own when the main conversation is there: its menu is a right click or the menu key", () => {
    const html = renderToStaticMarkup(<PersonaRow {...props} active={false} onMenu={() => {}} />);
    expect(html).not.toContain("<button");
    expect(html).not.toContain("对话操作");
    expect(html).toBe(renderToStaticMarkup(<PersonaRow {...props} active={false} />));
  });
  it("draws no ⋯ without it", () => {
    expect(renderToStaticMarkup(<PersonaRow {...props} main={undefined} active={false} />)).not.toContain("对话操作");
  });
  it("whose menu has only 复制会话 ID and 结束… after Open in new tab", () => {
    expect(conversationMenuItems(main, { main: true }).map((i) => i.key)).toEqual(["open-tab", "copy", "end"]);
  });
});

describe("a 常驻 lead row (#6214 keepTrailing)", () => {
  const lead: Session = { machine_id: "hub", session_id: "lead-a", title: "增长", cwd: "/", status: "idle", state: "idle", assistant: true };
  const props = { s: lead, k: "j:lead-a", reg: () => () => {}, hover: () => {}, to: { name: "session", mid: "hub", sid: "lead-a" } as const, go: () => () => {}, onMenu: () => {}, hint: "进行中 1 · 需要你 1", hintFull: true, showState: false, keepTrailing: true };
  it("keeps its counts visible and smoothly shifts them left on hover while revealing ⋯ at R0", () => {
    const html = renderToStaticMarkup(<SessionRow {...props} active={false} />);
    // the direction's name stays in the row even with no second line; the menu never replaces it
    expect(html).toContain("增长");
    // the counts stay visible on hover and smoothly shift left to clear the ⋯ overlay (#6214)
    const counts = html.match(/<span[^>]*>进行中 1 · 需要你 1<\/span>/)![0];
    expect(counts).not.toContain("group-hover/row:opacity-0");
    expect(counts).toContain("group-hover/row:mr-7");
    // the ⋯ sits in an absolute overlay at R0 with no static inline slot reserving empty space at rest
    const overlay = html.match(/<span data-row-more-overlay="true" class="([^"]*)"/)?.[1] ?? "";
    expect(overlay).toContain("absolute");
    expect(overlay).toContain("opacity-0");
    expect(overlay).toContain("group-hover/row:opacity-100");
    expect(overlay).not.toContain("sidebar-row-more-overlay");
    // and the anchor reserves no static overlay room of its own
    expect(link(html)).toMatch(/pr-0\b/);
  });
  it("draws its name once, with or without a second line (it read 「Per… Per…」 in a narrow sidebar)", () => {
    const named = { ...props, label: "Persona 产品" };
    expect(renderToStaticMarkup(<SessionRow {...named} active={false} />).match(/>Persona 产品</g)).toHaveLength(1);
    expect(renderToStaticMarkup(<SessionRow {...named} active />).match(/>Persona 产品</g)).toHaveLength(1);
    // a second line puts the name in the column, still once
    const busy = { ...named, showState: true, s: { ...lead, last_text: "整理了三条进展" } };
    expect(renderToStaticMarkup(<SessionRow {...busy} active={false} />).match(/>Persona 产品</g)).toHaveLength(1);
  });
  it("an ordinary row overlays its ⋯ transparently without a double-alpha scrim and fades its tail on hover", () => {
    const html = renderToStaticMarkup(<SessionRow {...rowProps} active={false} />);
    const overlay = html.match(/<span data-row-more-overlay="true" class="([^"]*)"/)?.[1] ?? "";
    expect(overlay).toContain("absolute");
    expect(overlay).not.toContain("sidebar-row-more-overlay");
    expect(overlay).toContain("opacity-0");
    expect(overlay).toContain("group-hover/row:opacity-100");
    expect(more(html)).toContain("size-6");
  });
});

describe("a session's associated tab name (#7595)", () => {
  const named: Session = { ...session, slot_id: "w1:t2", slot_name: "Release Review", pane_id: "w1:p1", updated_at: "2026-11-14T09:00:00Z" };
  // in the sidebar (data-sidebar-root), where a pointer's hover card is
  const render = (patch: Partial<Session>, extra = {}) => renderToStaticMarkup(<InSidebarRoot.Provider value><SessionRow {...rowProps} s={{ ...session, ...patch }} hint="Project" active={false} {...extra} /></InSidebarRoot.Provider>);
  const tabName = (label: string) => t("sidebar.tab_named", { label });

  // the Agents page has no hover card: its rows name the tab at their end
  it("is named at the row's end outside the sidebar", () => {
    const html = renderToStaticMarkup(<SessionRow {...rowProps} s={{ ...session, ...named }} active={false} />);
    expect(html).toContain(tabName("Release Review"));
  });

  // capped beside the row's end it read as one character and an ellipsis ("标…"): the row ends in its time, and the tab
  // is named in the row's hover card
  it("is named in the row's hover card, not at the row's end, and follows a rename", () => {
    const first = render(named);
    expect(first).not.toContain(tabName("Release Review"));
    expect(first).not.toContain("Release Review");
    expect(time(first)).toBe(when(named.updated_at));
    expect(first).not.toMatch(/>[^<]*Project[^<]*</);
    expect(hoverTab()).toBe("Release Review");

    render({ ...named, slot_name: "Triage" });
    expect(hoverTab()).toBe("Triage");
  });

  it("keeps the session title and the existing fallbacks", () => {
    const numeric = render({ ...named, slot_name: "2" });
    expect(numeric).toContain("整理文档");
    expect(hoverTab()).toBe("#2");

    const missing = render({ ...named, slot_id: undefined, slot_name: undefined, pane_id: undefined });
    expect(hoverTab()).toBeFalsy();
    expect(missing).toContain("整理文档");

    const unassociated = render({ ...named, slot_id: undefined, tab_id: undefined, slot_name: "Workspace name" });
    expect(hoverTab()).toBeFalsy();
    expect(unassociated).not.toContain("Workspace name");
    expect(unassociated).toContain("整理文档");

    render(named, { endRoom: true });
    expect(hoverTab()).toBe("Release Review");
    render({ ...named, status: "offline", state: "offline" });
    expect(hoverTab()).toBe("Release Review");
  });

  it("keeps the index-only fallback with a real association", () => {
    const indexOnly = render({ ...named, slot_name: undefined, slot_index: 2 });
    expect(hoverTab()).toBe("#2");
    expect(indexOnly).toContain("整理文档");
  });

  it("does not mint a localized identity from an unassociated structural fallback", () => {
    const html = render({ ...named, slot_id: undefined, tab_id: undefined, slot_name: "Workspace name", updated_at: undefined }, { tab: true, hint: undefined });
    expect(html).toContain("Workspace name");
    expect(html).not.toContain(tabName("Workspace name"));
    expect(hoverTab()).toBe("Workspace name");
  });
});

describe("a logical conversation's undelivered input on its row (#17431)", () => {
  const at = "2026-11-27T12:00:00Z";
  it("says how many wait, or that an expired one needs the owner, and leaves other rows alone", () => {
    const waiting: Session = { ...session, assistant: true, state: "working", undelivered: [
      { id: "head", text: "a", at, state: "waiting", reason: "awaiting_receipt", deadline: at },
      { id: "q", text: "b", at, state: "waiting", reason: "behind_unconfirmed", blocked_by: "head" },
    ] };
    const html = renderToStaticMarkup(<SessionRow {...rowProps} s={waiting} active={false} />);
    expect(html).toContain('data-undelivered-line="waiting"');
    expect(html).toContain(t("sidebar.undelivered_waiting", { count: 2 }));
    const expired: Session = { ...waiting, state: "needs_you", undelivered: [...waiting.undelivered!, { id: "old", text: "c", at, state: "failed", reason: "receipt_expired" }] };
    const alert = renderToStaticMarkup(<SessionRow {...rowProps} s={expired} active={false} />);
    expect(alert).toContain('data-undelivered-line="expired"');
    expect(alert).toContain('role="alert"');
    expect(alert).toContain(t("sidebar.undelivered_expired", { count: 1 }));
    // #10194's kept messages say it in their bubbles alone; a row without any draws nothing new
    const kept: Session = { ...session, undelivered: [{ id: "k", text: "d", at, state: "failed" }] };
    expect(renderToStaticMarkup(<SessionRow {...rowProps} s={kept} active={false} />)).not.toContain("data-undelivered-line");
    expect(renderToStaticMarkup(<SessionRow {...rowProps} active={false} />)).not.toContain("data-undelivered-line");
  });
});

describe("isSplitStagePath", () => {
  it("detects Split Stage at the root and under reverse-proxy sub-paths", () => {
    expect(isSplitStagePath("/split", "")).toBe(true);
    expect(isSplitStagePath("/split/", "")).toBe(true);
    expect(isSplitStagePath("/persona/split", "/persona")).toBe(true);
    expect(isSplitStagePath("/persona/split/", "/persona")).toBe(true);
  });

  it("rejects non-split paths and mismatched sub-path prefixes", () => {
    expect(isSplitStagePath("/overview", "")).toBe(false);
    expect(isSplitStagePath("/s/mac/s1", "")).toBe(false);
    expect(isSplitStagePath("/split/extra", "")).toBe(false);
    expect(isSplitStagePath("/persona/overview", "/persona")).toBe(false);
    expect(isSplitStagePath("/personax/split", "/persona")).toBe(false);
    expect(isSplitStagePath("/persona/split/extra", "/persona")).toBe(false);
  });
});

describe("SessionRow scheduled-task origin fallback (#25038)", () => {
  it("draws the Scheduled origin mark from taskChats or background when a hub omits origin", () => {
    const taskChats = buildTaskChatFallback([{ id: "t1", title: "Morning Brief", run_session_id: "s1" }], [], "main");
    const conv: Session = { ...session, assistant: true, session_id: "s1", origin: undefined };
    const plain = renderToStaticMarkup(<SessionRow {...rowProps} s={conv} showState={false} active={false} />);
    expect(plain).not.toContain("data-origin-mark");

    const fromTask = renderToStaticMarkup(<SessionRow {...rowProps} s={conv} showState={false} active={false} taskChats={taskChats} />);
    expect(fromTask).toContain('data-origin-mark="task"');

    const fromBg = renderToStaticMarkup(<SessionRow {...rowProps} s={{ ...conv, session_id: "bg" }} showState={false} active={false} background="bg" />);
    expect(fromBg).toContain('data-origin-mark="task"');

    const explicitUser = renderToStaticMarkup(<SessionRow {...rowProps} s={{ ...conv, origin: "user" }} showState={false} active={false} taskChats={taskChats} />);
    expect(explicitUser).not.toContain("data-origin-mark");
  });
});
