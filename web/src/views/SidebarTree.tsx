// The Agents section's trees (by to-do, repository, space, machine, terminal) and the rows they hold. Imports only
// SidebarParts and SidebarRows among the sidebar's files.
import { Fragment, memo, useCallback, useContext, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { SidebarOrderMark } from "./SidebarOrderMark";
import { t } from "../i18n";
import { isSpaceMuted } from "../lib/agent-filter";
import { isQuiet, sessionHost, type AgentMutes, type Space } from "../lib/agent-groups";
import { engineName } from "../lib/engine-names";
import { activityOf, baseName, sessionTitle } from "../lib/format";
import { filedSessionRoute } from "../lib/filed-session-route";
import { holdSidebarScroll } from "../lib/sidebar-api";
import { sidebarKeepPlace } from "../lib/labs";
import { openNewAgent } from "../lib/new-agent";
import { useHeldSeenOrder } from "../lib/seen-rows";
import { showsWorktreeLevel, type RepoMachine, type RepoTree, type RepoWorktree } from "../lib/agent-repos-core";
import { paneRoute, tabRowKeys, type ChildStates, type HerdrMachine, type HerdrSpace, type HerdrTab } from "../lib/herdr-tree";
import { machineWithHub } from "../lib/mesh";
import { agentLabel } from "../lib/mentions";
import { href, navigate, type Route } from "../lib/router";
import { rememberSessionRow, useStore } from "../lib/store";
import { SectionAddView } from "./SectionAdd";
import { useAgentRowStyle, type AgentRowStyle } from "../lib/agents-display";
import { treeStateLabel, type LooseGroup, type TodoTree, type TreeProject, type TreeAgent, type TreeState, type TreeTodo } from "../lib/todo-tree";
import { findTodoForSpace, openTodoFromTag } from "../lib/todos";
import type { AgentState, Machine, Session } from "../lib/types";
import { Collapse, cx, SidebarFoldChevron } from "../ui/atoms";
import { StatusMark, StateTally } from "../ui/StatusMark";
import { CodingAgentAvatar } from "../ui/CodingAgentAvatar";
import { foldedCounts, hasFoldedCounts } from "../lib/folded-counts";
import { Icon, type IconName } from "../ui/icons";
import { useRpgRoleIcons, type RpgRole } from "../ui/RpgRoleIcon";
import { InfoTip } from "../ui/InfoTip";
import { machineNode, termPaneNode, termSpaceNode, termTabNode, type MenuNode } from "../lib/node-menu-model";
import { AtsSessionGroup } from "./agents/AtsSessionGroup";
import { contextMenuProps } from "../ui/context-menu";
import type { MenuAt } from "../ui/menu-model";
import type { TermSpace } from "../lib/terminals";
import { LocateGeneration, useFolded } from "../lib/use-folded";
import { stateCount, stateName, type WaitReason } from "../lib/state-labels";
import { neverConnected } from "../lib/computer-reads";
import { type GoFn, GroupCount, holdsRow, type NodeMenuFn, type RegFn, rowKey, type RowMenuFn, Section, SidebarGroup } from "./SidebarParts";
import { InGroupFill, SessionRow, ShellRow, UnreadTally, unreadShown } from "./shell/navigation/SidebarRows";
import { WindowedRows } from "./WindowedRows";
import { workspacePin, type WorkspaceTarget } from "../lib/workspace-catalog";
import { selectWorkspace, useWorkspaceSelection } from "../lib/workspace-selection";
import { DirectionCountsText, DirectionStateText } from "./DirectionMarks";
import { storedValue, storeValue } from "../lib/compatibility";
import { repoPlacementKey } from "../lib/sidebar-code-projects";
import { spaceGroupLabel } from "../lib/space-name";

/** In a task's tree, keep a distinct human title; never fall back to the checkout's name. */
function taskAgentLabel(s: Session, task: string, position: number): string {
  const title = s.title?.trim();
  if (title && title !== task.trim() && title !== baseName(s.cwd) && title !== baseName(s.worktree) && !/[/\\]|^[a-z0-9]+(?:[-_][a-z0-9]+)+$/.test(title)) return title;
  return t("sidebar.task_agent_number", { n: position });
}

type TreeRowProps = { showHost?: boolean; /** Before each agent row's glide key and its children's fold key: a second copy of a row (the sidebar's 常驻 tree) keeps its own, apart from the Agents list's. */ keyPrefix?: string; reg: RegFn; hover: (k: string | null) => void; activeKey: string; go: GoFn; onRowMenu?: RowMenuFn; onNavigate?: () => void };

const TREE_TONE: Record<TreeState, string> = { needs_you: "text-status-needs-ink", working: "text-orange", bg_waiting: "text-status-waiting", waiting: "text-ink-2", done: "text-ink-3" };

/** "Needs you" / "Working" / "Done" at the end of a tree node's line; `label`: a to-do's own word for it (the To-dos
 *  page's, #6458), in the color of the state it ranks as, but for a waiting to-do's (`wait`, #11090): Needs you's
 *  attention when it waits on the owner, the neutral one otherwise. */
const TreeStateText = memo(function TreeStateText({ state, label, wait }: { state: TreeState; label?: string; wait?: WaitReason }) {
  const tone = wait ? (wait === "owner" ? TREE_TONE.needs_you : TREE_TONE.waiting) : TREE_TONE[state];
  return <span className={cx("shrink-0 text-[11px] font-semibold whitespace-nowrap", tone)} data-tree-state={wait}>{label ?? treeStateLabel(state)}</span>;
});

// The tree's rows are memoized, and a push hands them the nodes it did not change as the same objects (shareTree), so
// only the branches a push changed render again. The open row's key goes only to the branch that holds it ("" to the
// others, where holdsRow and `active` come out the same), so opening another agent re-renders just two branches.

/** `activeKey` for a branch holding these sessions, else "". */
const within = (sessions: readonly Session[], activeKey: string) => (activeKey && holdsRow(sessions, activeKey) ? activeKey : "");
/** `activeKey` for an agent's branch (it and the agents it spawned), else "". */
const withinAgent = (a: TreeAgent, activeKey: string): string => (activeKey && (rowKey(a.session) === activeKey || a.children.some((c) => withinAgent(c, activeKey))) ? activeKey : "");

/** Agents "By to-do" (#2526, #6458): the open to-dos at the top level, each over its agents (a spawned agent under the
 *  one that spawned it), then "Not on a to-do" (the ones opened in a terminal too, #6591), all rows of one kind; `after`
 *  (the sidebar's "Recent (not running)") last, in the same row. No repository or folder rows: those groupings have tabs
 *  of their own.
 *  "By pinned" (#4352, `sections`): its directions are sections over their tasks, and the groups follow as sections. */
export function TodoTreeView({ tree, activeKey, sections, after, ...p }: { tree: TodoTree; sections?: boolean; after?: React.ReactNode } & TreeRowProps) {
  return (
    <>
      {/* each top-level entry marks where it starts, for Forward to's order (views/SidebarOrderMark.tsx) */}
      {tree.projects.map((pr) => (
        <Fragment key={pr.key}>
          <SidebarOrderMark title={pr.name} sessions={pr.sessions} />
          <TreeProjectSection k={pr.key} name={pr.name} state={pr.state} folded={pr.folded} sessions={pr.sessions} todos={pr.todos} direction={pr.direction} activeKey={within(pr.sessions, activeKey)} {...p} />
        </Fragment>
      ))}
      {tree.todos.map((td) => (
        <Fragment key={td.key}>
          <SidebarOrderMark title={td.name} sessions={td.sessions} />
          <TreeTodoRows td={td} top {...p} activeKey={within(td.sessions, activeKey)} />
        </Fragment>
      ))}
      {tree.loose.map((g) => (
        <Fragment key={g.key}>
          <SidebarOrderMark title={g.name} sessions={g.sessions} />
          <LooseBranch g={g} section={sections} {...p} activeKey={within(g.sessions, activeKey)} />
        </Fragment>
      ))}
      {after}
    </>
  );
}

/** A section's title in the trees: its mark and its name ("By pinned"'s directions, and the groups beside them). */
function SectionTitle({ icon, rpgRole, name }: { icon: IconName; rpgRole?: RpgRole; name: string }) {
  const rpgIcons = useRpgRoleIcons();
  return <span className="flex min-w-0 items-center gap-1.5">{rpgIcons && rpgRole ? <rpgIcons.RpgRoleIcon role={rpgRole} size={18} /> : <Icon name={icon} size={12} stroke={2} className="shrink-0 text-ink-3" />}<span className="truncate normal-case tracking-normal text-[11.5px] text-ink-2">{name}</span></span>;
}

const TreeProjectSection = memo(function TreeProjectSection({ k, name, state, folded: initial, sessions, todos, direction, ...p }: { k: string; name: string; state: TreeState; folded: boolean; sessions: Session[]; todos: TreeTodo[]; direction?: TreeProject["direction"] } & TreeRowProps) {
  const [folded, toggle] = useFolded(k, initial, { follow: true, holds: holdsRow(sessions, p.activeKey) });
  return (
    <Section
      title={<SectionTitle icon={direction ? (direction.secretary ? "person" : "target") : "folder"} rpgRole={direction ? (direction.secretary ? "wizard" : "wraith") : undefined} name={name} />}
      folded={folded}
      onToggle={toggle}
      // a pinned direction (#4352) shows what it has going (its arc, its 等你 N, #6626) instead of one state word
      right={direction ? <DirectionCountsText direction={direction} /> : <TreeStateText state={state} />}
    >
      {todos.map((td) => <TreeTodoRows key={td.key} td={td} {...p} activeKey={within(td.sessions, p.activeKey)} />)}
    </Section>
  );
});

/** Leading disclosure chevron size shared with `--sidebar-branch-chevron` in styles.css (`sidebar-branch-start`). */
export const TREE_BRANCH_CHEVRON_SIZE = 9;

/** A branch's count with what it counts, and its state: "3 Waiting". None for an empty group's state. */
function BranchEnd({ n, state, label }: { n: number; state?: TreeState; label?: string }) {
  return (
    <>
      {n !== 1 && <GroupCount n={n} label={t("sidebar.agent_count", { count: n })} />}
      {state && <TreeStateText state={state} label={label} />}
    </>
  );
}

/**
 * One branch of "By to-do" (#6458): a to-do or a group of agents, as one kind of row whatever it is. The chevron that folds
 * it, its mark, its title, an ⓘ for a group, then its count and its state, each in the same place; `top`: one of the
 * list's sticky group headings (a grouping's top level, DESIGN_SYSTEM 3.4, which Collapse all reads), else a row inside a
 * section. Its body is `children`, or `empty` said in their place when there are none. The row selects no text: a
 * press-and-drag over the rows that fold groups painted the theme's grey selection behind each of their lines (#6458).
 * On a touch screen the row is 44 px tall and a tap anywhere on it folds it: the chevron's touch-hit square, its button
 * unpositioned there, takes the row as its box, under the positioned controls that keep their own taps (the to-do's link,
 * the ⓘ) and over the words, the count and the state.
 */
export function TreeBranch({ branch, top, folded, onToggle, toggleLabel, icon, title, info, end, empty, alignDirectionEnd, children }: { branch: string; top?: boolean; folded: boolean; /** None: nothing to unfold, the title stays in the column. */ onToggle?: () => void; toggleLabel: string; icon?: IconName; title: React.ReactNode; info?: React.ReactNode; end: React.ReactNode; empty?: string; alignDirectionEnd?: boolean; children?: React.ReactNode }) {
  const row = (
    <div
      data-tree-branch-row
      className={cx(
        "relative z-10 flex w-full min-w-0 select-none items-center rounded-control py-1 text-label text-ink-2 hover:bg-hover [@media(pointer:coarse)]:min-h-11",
        alignDirectionEnd ? "gap-2 pl-6 sidebar-direction-end" : "gap-1.5 pl-2 pr-2",
      )}
    >
      {onToggle ? (
        <button
          type="button"
          aria-expanded={!folded}
          aria-label={toggleLabel}
          onClick={onToggle}
          className={
            alignDirectionEnd
              ? "touch-hit absolute left-2 top-1/2 flex h-5 w-3 -translate-y-1/2 items-center justify-center rounded-chip text-ink-3 hover:text-ink [@media(pointer:coarse)]:static [@media(pointer:coarse)]:translate-y-0"
              : "touch-hit flex shrink-0 items-center [@media(pointer:coarse)]:static"
          }
        >
          <SidebarFoldChevron
            open={!folded}
            size={TREE_BRANCH_CHEVRON_SIZE}
            className={cx(!alignDirectionEnd && "text-ink-3", "opacity-80 transition-transform")}
          />
        </button>
      ) : !alignDirectionEnd ? (
        <span aria-hidden className="invisible flex shrink-0 items-center"><Icon name="chevron" size={TREE_BRANCH_CHEVRON_SIZE} stroke={2.4} /></span>
      ) : null}
      {icon && (
        alignDirectionEnd ? (
          <span className="inline-flex w-5 shrink-0 items-center justify-center">
            <Icon name={icon} size={13} stroke={1.9} className="shrink-0 text-ink-3" />
          </span>
        ) : (
          <Icon name={icon} size={11} stroke={2} className="shrink-0 text-ink-3" />
        )
      )}
      {title}
      {info}
      {end}
    </div>
  );
  const body = (
    <Collapse open={!folded} sidebarFold>
      <div data-tree-branch-list className={cx("flex flex-col gap-px", alignDirectionEnd ? "pl-6" : "sidebar-indent")} inert={folded || undefined}>
        {children ?? (empty ? <EmptyHint text={empty} /> : null)}
      </div>
    </Collapse>
  );
  return (
    <div data-tree-branch={branch} className="mt-px">
      {top ? <SidebarGroup heading={row}>{body}</SidebarGroup> : <>{row}{body}</>}
    </div>
  );
}

/** What an open group with nothing in it says: what it would hold (#6458). */
function EmptyHint({ text }: { text: string }) {
  return <p className="select-none px-2 py-1 text-label leading-[1.45] text-ink-3">{text}</p>;
}

/** A group's title: it folds the group, as its chevron does. */
function GroupTitle({ name, onToggle }: { name: string; onToggle: () => void }) {
  return <button type="button" onClick={onToggle} className="min-w-0 truncate text-left font-medium text-ink">{name}</button>;
}

/** A group of agents beside the to-dos (#6458): "Not on a to-do" and the sidebar's "Recent (not running)". Its count,
 *  the most urgent of its agents' states, and, where its name does not say it (`hint`), an ⓘ saying what it holds, which
 *  is also what an open, empty group says. `section`: drawn as the section headings around it are (the "By pinned"
 *  grouping's). */
export function GroupBranch({ branch, name, hint, icon, n, state, label, folded, onToggle, section, children }: { branch: string; name: string; hint?: string; icon: IconName; n: number; state: TreeState; /** said in place of `state`'s word (agentGroupLabel) */ label?: string; folded: boolean; onToggle: () => void; section?: boolean; children?: React.ReactNode }) {
  const said = n > 0 ? state : undefined;
  const info = hint ? <InfoTip name={name} text={hint} /> : null;
  const body = n > 0 ? children : undefined;
  if (section) {
    return (
      <Section
        title={<SectionTitle icon={icon} name={name} />}
        folded={folded}
        onToggle={onToggle}
        right={<span className="flex shrink-0 items-center gap-1.5">{info}<BranchEnd n={n} state={said} label={label} /></span>}
      >
        {body ?? (hint ? <EmptyHint text={hint} /> : null)}
      </Section>
    );
  }
  return (
    <TreeBranch branch={branch} top folded={folded} onToggle={onToggle} toggleLabel={name} icon={icon} title={<GroupTitle name={name} onToggle={onToggle} />} info={info} end={<><span className="flex-1" /><BranchEnd n={n} state={said} label={label} /></>} empty={hint}>
      {body}
    </TreeBranch>
  );
}

/** "Not on a to-do": its agents directly under it, no repository rows (#6458); a row opened in a terminal ends with its
 *  source mark, as everywhere (#6591). */
const LooseBranch = memo(function LooseBranch({ g, section, ...p }: { g: LooseGroup; section?: boolean } & TreeRowProps) {
  const [folded, toggle] = useFolded(g.key, g.folded, { follow: true, holds: holdsRow(g.sessions, p.activeKey) });
  return (
    <GroupBranch branch={g.key} name={g.name} hint={g.hint} icon="layers" n={g.sessions.length} state={g.state} label={g.label} folded={folded} onToggle={toggle} section={section}>
      <WindowedRows items={g.agents} holds={(a) => withinAgent(a, p.activeKey) !== ""} render={(a) => <TreeAgentRows key={a.key} a={a} depth={0} {...p} activeKey={withinAgent(a, p.activeKey)} />} />
    </GroupBranch>
  );
});

/** One todo and its agents under its own folding line (`top`: at the list's top level, "By to-do"); a direction tree's
 *  task (#4352) says its task state. */
export const TreeTodoRows = memo(function TreeTodoRows({ td, top, alignDirectionEnd, ...p }: { td: TreeTodo; top?: boolean; alignDirectionEnd?: boolean } & TreeRowProps) {
  const [folded, toggle] = useFolded(td.key, td.folded, { follow: true, holds: holdsRow(td.sessions, p.activeKey) });
  const count = td.sessions.length;
  const single = td.taskState && count === 1 ? td.sessions[0] : undefined;
  const unfolds = !single && (td.agents.length > 0 || !td.taskState);
  // the link takes the touch row's height (touch-hit; the words truncate inside it, which would clip its square), so a
  // finger just off the words opens the to-do rather than folding it
  const title = td.todoId ? (
    <a href={href({ name: "todos", id: td.todoId })} onClick={(e) => { if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return; e.preventDefault(); openTodoFromTag(td.todoId!, navigate, p.onNavigate); }} className="touch-hit min-w-0 flex-1 font-medium text-ink hover:underline"><span className="block truncate">{td.name}</span></a>
  ) : (
    <button type="button" onClick={toggle} className="min-w-0 flex-1 truncate text-left">{td.name}</button>
  );
  const state = td.taskState ? (
    <DirectionStateText state={td.taskState} waitKind={td.wait} />
  ) : td.status === "usage_limit" ? (
    <span className="shrink-0 text-[11px] font-semibold whitespace-nowrap text-orange">{t("lib-usage-limit.short")}</span>
  ) : (
    <TreeStateText state={td.state} label={td.statusLabel} wait={td.wait} />
  );
  return (
    <TreeBranch
      branch={td.todoId ? `todo:${td.todoId}` : td.key}
      top={top}
      alignDirectionEnd={alignDirectionEnd}
      folded={folded}
      onToggle={unfolds ? toggle : undefined}
      toggleLabel={t("sidebar.task_agents", { name: td.name })}
      icon={td.todoId ? "todo" : undefined}
      title={title}
      end={<>
        {single && <TaskAgentLink s={single} task={td.name} go={p.go} />}
        {td.goalProgress && <GroupCount n={`${td.goalProgress.done}/${td.goalProgress.total}`} label={`${td.goalProgress.done}/${td.goalProgress.total}`} dataGoalProgress={`${td.goalProgress.done}/${td.goalProgress.total}`} />}
        {count > 1 && <span className="min-w-0 truncate text-submeta text-ink-3">{t("sidebar.agent_count", { count })}</span>}
        {state}
      </>}
    >
      {unfolds && <WindowedRows items={td.agents} holds={(a) => withinAgent(a, p.activeKey) !== ""} render={(a, i) => <TreeAgentRows key={a.key} a={a} depth={0} {...p} alignDirectionEnd={alignDirectionEnd} taskTitle={td.name} position={i + 1} activeKey={withinAgent(a, p.activeKey)} />} />}
    </TreeBranch>
  );
});

function TaskAgentLink({ s, task, go }: { s: Session; task: string; go: GoFn }) {
  const rpgIcons = useRpgRoleIcons();
  const to = { name: "session" as const, mid: s.machine_id, sid: s.session_id };
  const label = t("sidebar.open_task_agent", { name: task });
  return (
    <SectionAddView
      icon="chat"
      iconNode={rpgIcons ? <rpgIcons.RpgRoleIcon role={rpgIcons.sessionRpgRole(s)} size={18} title={label} decorative /> : undefined}
      href={href(to)}
      label={label}
      onClick={(e) => { rememberSessionRow(s); keepPlaceGo(go, s)(to)(e); }}
    />
  );
}

/** A to-do group's copy of an Agent row (a key prefix): with Labs › "Keep the sidebar in place" on, opening it leaves the
 *  sidebar's scroll where it is instead of revealing its row in the Agents section (#21604). Off, `go` as it was. */
function keepPlaceGo(go: GoFn, s: Session): GoFn {
  return (to, open) => {
    const click = go(to, open);
    return (e) => {
      if (sidebarKeepPlace()) holdSidebarScroll(`s:${s.machine_id}/${s.session_id}`);
      click(e);
    };
  };
}

/** A single Agent is the conversation's child, with a separate route to any backing to-do. */
export function ConversationAgentRow({ session, todo, needsYou, keyPrefix, reg, hover, go }: {
  session: Session;
  todo?: { id: string; title: string };
  needsYou?: boolean;
} & Pick<TreeRowProps, "keyPrefix" | "reg" | "hover" | "go">) {
  const conversations = useStore((s) => s.assistant?.conversations);
  const rpgIcons = useRpgRoleIcons();
  const to = filedSessionRoute(session, session, conversations);
  const todoRoute: Route | undefined = todo && { name: "todos", id: todo.id };
  const key = `${keyPrefix}s:${session.machine_id}/${session.session_id}`;
  const ref = useMemo(() => reg(key), [reg, key]);
  const state = needsYou ? "needs_you" : activityOf(session);
  const title = sessionTitle(session);
  const todoLabel = todo && t("sidebar.open_backing_todo", { title: todo.title });

  return (
    <div className="relative z-10 flex min-w-0 items-center rounded-control text-tree-row hover:bg-hover" ref={ref} onMouseEnter={() => hover(key)}>
      <a
        data-conversation-agent
        href={href(to)}
        onClick={(e) => {
          if (to.name === "session") rememberSessionRow(session);
          keepPlaceGo(go, session)(to)(e);
        }}
        onFocus={() => hover(key)}
        onBlur={() => hover(null)}
        className="sidebar-row flex min-w-0 flex-1 items-center gap-1.5 rounded-control px-2 text-ink [@media(pointer:coarse)]:min-h-11"
      >
        <StatusMark state={state} size="sm" label={false} />
        {rpgIcons ? <rpgIcons.RpgRoleIcon role={rpgIcons.sessionRpgRole(session)} size={18} decorative /> : <CodingAgentAvatar session={session} size={16} markSize={15} ring="canvas" decorative />}
        <span className="min-w-0 flex-1 truncate">{title}</span>
        <span className={cx("shrink-0 whitespace-nowrap text-submeta", state === "working" ? "text-orange" : state === "needs_you" ? "text-status-needs-ink" : "text-ink-3")}>{stateName(state)}</span>
      </a>
      {todoRoute && (
        <a
          data-conversation-agent-todo
          href={href(todoRoute)}
          onClick={go(todoRoute)}
          aria-label={todoLabel}
          title={todoLabel}
          className="flex size-6 shrink-0 items-center justify-center rounded-control text-ink-3 hover:bg-hover-2 hover:text-ink [@media(pointer:coarse)]:size-11"
        >
          <Icon name="todo" size={12} stroke={2} />
        </a>
      )}
    </div>
  );
}

/** An agent and, folded under it, the agents it spawned for the same todo. */
const TreeAgentRows = memo(function TreeAgentRows({ a, depth, showHost, keyPrefix = "", reg, hover, activeKey, go, onRowMenu, taskTitle, position = 1, alignDirectionEnd }: { a: TreeAgent; depth: number; taskTitle?: string; position?: number; alignDirectionEnd?: boolean } & TreeRowProps) {
  const subtree = (n: TreeAgent): Session[] => n.children.flatMap((c) => [c.session, ...subtree(c)]);
  const [folded, toggle] = useFolded(keyPrefix + a.key + ":children", a.folded, { follow: true, holds: holdsRow(subtree(a), activeKey) });
  const s = a.session;
  const key = `${keyPrefix}s:${s.machine_id}/${s.session_id}`;
  const slotWidth = depth === 0 ? "w-5" : "w-3";
  return (
    <div style={!alignDirectionEnd && depth ? { paddingLeft: 12 } : undefined}>
      <div className="flex items-center">
        {a.children.length > 0 && (
          <button
            type="button"
            aria-expanded={!folded}
            aria-label={t("lib-todo-tree.spawned_agents", { count: a.children.length })}
            onClick={toggle}
            className={
              alignDirectionEnd
                ? cx("touch-hit relative z-10 flex h-5 shrink-0 items-center justify-center rounded-chip text-ink-3 hover:text-ink", slotWidth)
                : "touch-hit relative z-10 -mr-1 flex size-4 shrink-0 items-center justify-center text-ink-3"
            }
          >
            <SidebarFoldChevron open={!folded} size={9} className="opacity-80 transition-transform" />
          </button>
        )}
        {alignDirectionEnd && a.children.length === 0 && (
          <span aria-hidden className={cx("shrink-0", slotWidth)} />
        )}
        <div className="min-w-0 flex-1">
          <SessionRow s={s} spawned={depth > 0} label={taskTitle === undefined ? undefined : taskAgentLabel(s, taskTitle, position)} hideTitleDetail={taskTitle !== undefined} alignDirectionEnd={alignDirectionEnd} k={key} reg={reg} hover={hover} active={activeKey === key} to={{ name: "session", mid: s.machine_id, sid: s.session_id }} go={keyPrefix ? keepPlaceGo(go, s) : go} host={showHost && sessionHost(s) !== "herdr" && sessionHost(s) !== "botmux" ? engineName(sessionHost(s)) : undefined} onMenu={onRowMenu} />
        </div>
      </div>
      {a.children.length > 0 && (
        <Collapse open={!folded} sidebarFold>
          <div className={alignDirectionEnd ? "ml-[9.5px] flex flex-col gap-px border-l border-line-strong pl-[9.5px]" : "flex flex-col gap-px border-l sidebar-guide ml-2"} inert={folded || undefined}>
            {a.children.map((c, i) => <SpawnedAgentRows key={c.key} a={c} depth={depth + 1} taskTitle={taskTitle} position={i + 1} showHost={showHost} keyPrefix={keyPrefix} reg={reg} hover={hover} activeKey={withinAgent(c, activeKey)} go={go} onRowMenu={onRowMenu} alignDirectionEnd={alignDirectionEnd} />)}
          </div>
        </Collapse>
      )}
    </div>
  );
});
// the memo again, for the spawned agents' rows: inside the function above, its own name is the bare function
const SpawnedAgentRows = TreeAgentRows;

/** Exact-target hooks for workspace menus and empty selections. The tree never infers action destinations from cwd. */
export interface WorkspaceTreeActions {
  onSelectWorkspace?: (target: WorkspaceTarget) => void;
  onWorkspaceMenu?: (target: WorkspaceTarget, anchor: HTMLElement, at?: MenuAt) => void;
}

const holdsWorkspace = (w: RepoWorktree, key?: string): boolean => Boolean(key && (w.key === key || w.children.some((child) => holdsWorkspace(child, key))));

/** A conversation's sidebar key, scoped the same way as the projection's rows (session ids are unique within the shown manager). */
const holdsConversation = (conversations: readonly Session[] | undefined, activeKey: string) => Boolean(conversations?.some((c) => activeKey === `j:${c.session_id}`));
type CodeProjectTreeProps = {
  conversations?: ReadonlyMap<string, Session[]>;
  renderConversation?: (s: Session) => React.ReactElement;
  arrangeConversationDown?: (e: React.PointerEvent<HTMLElement>) => void;
  preloadConversationArrange?: () => void;
};
type ConversationArrangeProps = Pick<CodeProjectTreeProps, "arrangeConversationDown" | "preloadConversationArrange">;

function conversationArrangeProps(props: ConversationArrangeProps) {
  return { onPointerDown: props.arrangeConversationDown, onPointerEnter: props.preloadConversationArrange };
}

/** A separate chat tally keeps the existing Agent count and its definitions unchanged when a machine or the whole
 *  Agents block is folded. Only unread conversations hidden by that fold are added. */
function HiddenConversationUnread({ conversations, show }: { conversations?: readonly Session[]; show: boolean }) {
  const unread = show ? conversations?.filter(unreadShown).length ?? 0 : 0;
  return <UnreadTally n={unread} />;
}

/** One computer in the repository tree (#2108 / #2126): header folds the whole computer; flat when only one computer has agents. */
export function RepoMachineSection({ m, flat, machines, reg, hover, activeKey, go, onRowMenu, conversations, renderConversation, arrangeConversationDown, preloadConversationArrange, ...actions }: { m: RepoMachine; flat: boolean; machines: Machine[]; reg: RegFn; hover: (k: string | null) => void; activeKey: string; go: GoFn; onRowMenu: RowMenuFn } & WorkspaceTreeActions & CodeProjectTreeProps) {
  const online = m.machine.online;
  const selected = useWorkspaceSelection();
  const onSelectWorkspace = (target: WorkspaceTarget) => { selectWorkspace(target); actions.onSelectWorkspace?.(target); };
  const repoConversations = (key: string) => conversations?.get(repoPlacementKey(m.machine.id, key));
  const machineConversations = m.repos.flatMap((r) => repoConversations(r.key) ?? []);
  const arrange = { arrangeConversationDown, preloadConversationArrange };
  const [folded, toggle] = useFolded(m.foldKey, !online, { holds: Boolean(m.ats?.some((s) => rowKey(s) === activeKey)) || m.repos.some((r) => holdsConversation(repoConversations(r.key), activeKey) || r.worktrees.some((w) => holdsRow(w.navigationTree ?? w.tree, activeKey) || holdsWorkspace(w, selected))) });
  const atsBlock = m.ats && m.ats.length > 0 ? <AtsSidebarSessions rows={m.ats} reg={reg} hover={hover} activeKey={activeKey} go={go} onRowMenu={onRowMenu} /> : null;
  const repos = m.repos.map((tree) => <RepoSection key={tree.key} tree={tree} reg={reg} hover={hover} activeKey={activeKey} go={go} onRowMenu={onRowMenu} selected={selected} conversations={repoConversations(tree.key)} renderConversation={renderConversation} {...arrange} {...actions} onSelectWorkspace={onSelectWorkspace} />);
  if (flat) return <>{atsBlock}{repos}</>;
  return (
    <SidebarGroup className="mt-3" heading={
      <div className="group/sec flex items-center gap-1 px-2 pb-0.5">
        <button type="button" aria-expanded={!folded} onClick={toggle} className="relative z-10 flex min-h-7 min-w-0 flex-1 items-center gap-1.5 whitespace-nowrap text-left [@media(pointer:coarse)]:min-h-11">
          <span aria-hidden className={cx("size-1.5 shrink-0 rounded-full", online ? "bg-green" : "bg-line-strong")} />
          <span className={cx("min-w-0 truncate text-[12.5px] font-semibold", online ? "text-ink" : "text-ink-3")}>{machineWithHub(m.machine.id, machines)}</span>
          <span className="sr-only">{online ? t("sidebar.online") : neverConnected(m.machine) ? t("sidebar.not_connected_yet") : t("sidebar.offline")}</span>
          <SidebarFoldChevron open={!folded} className="shrink-0 text-ink-3 transition-transform" />
        </button>
        {!online ? (
          <span className="shrink-0 text-[10.5px] whitespace-nowrap text-ink-3">{neverConnected(m.machine) ? t("sidebar.not_connected_yet") : t("sidebar.offline")}</span>
        ) : (
          <SessionTally sessions={m.sessions} folded={folded} />
        )}
        <HiddenConversationUnread conversations={machineConversations} show={folded} />
        <FoldChevron folded={folded} toggle={toggle} />
      </div>
      }>
      <Collapse open={!folded} sidebarFold unclipped>
        <div className="flex flex-col gap-px" inert={folded || undefined}>
          {atsBlock}
          {repos}
        </div>
      </Collapse>
    </SidebarGroup>
  );
}

/** One repository on one machine ("By repo"): its working trees under it, the main checkout marked and first. Its Agent
 *  rows name neither the repository nor the tree: the headings above them do (DESIGN_SYSTEM 3.4, #13454). */
function RepoSection({ tree, reg, hover, activeKey, go, onRowMenu, selected, conversations, renderConversation, arrangeConversationDown, preloadConversationArrange, ...actions }: { tree: RepoTree; reg: RegFn; hover: (k: string | null) => void; activeKey: string; go: GoFn; onRowMenu: RowMenuFn; selected?: string; conversations?: readonly Session[]; renderConversation?: (s: Session) => React.ReactElement } & WorkspaceTreeActions & ConversationArrangeProps) {
  const [folded, toggle] = useFolded(tree.key, false, { holds: holdsConversation(conversations, activeKey) || tree.worktrees.some((w) => holdsRow(w.navigationTree ?? w.tree, activeKey) || holdsWorkspace(w, selected)) });
  const row = (s: Session) => {
    const key = `s:${s.machine_id}/${s.session_id}`;
    return <SessionRow key={key} s={s} k={key} reg={reg} hover={hover} active={activeKey === key} to={{ name: "session", mid: s.machine_id, sid: s.session_id }} go={go} onMenu={onRowMenu} />;
  };
  // A lone main checkout, or a lone tree named like its repository, needs no extra level. A host's workspace drawn so
  // gives the heading its marks and its menu, as a space's heading has them By project.
  const flat = !showsWorktreeLevel(tree);
  const lone = flat ? tree.worktrees[0]! : undefined;
  const target = lone?.target && actions.onWorkspaceMenu ? lone.target : undefined;
  const unread = <HiddenConversationUnread conversations={conversations} show={folded} />;
  const right = <>{target ? <span className={cx(MENU_HIDES, MENU_TOUCH_ROOM)}>{unread}</span> : unread}{target && <HeadingMenuButton label={t("workspace-tree.actions", { name: tree.name })} onOpen={(el) => actions.onWorkspaceMenu!(target, el)} />}</>;
  const conversationRows = conversations?.length && renderConversation ? (
    <div data-code-project-chats={tree.key} {...conversationArrangeProps({ arrangeConversationDown, preloadConversationArrange })} className={cx("flex flex-col gap-px", !flat && "ml-2 mt-1 border-l sidebar-guide pl-2")}>
      <WindowedRows items={conversations} holds={(c) => activeKey === `j:${c.session_id}`} render={renderConversation} />
    </div>
  ) : null;
  return (
    <Section
      title={
        <span className="flex min-w-0 items-center gap-1.5">
          <Icon name="folder" size={12} stroke={2} className="shrink-0 text-ink-3" />
          <span className="truncate">{tree.name}</span>
          {lone?.workspace && <SpaceMarks pinned={workspacePin(lone.workspace) !== undefined} muted={false} />}
          {lone?.workspace?.available === false && <span title={t("workspace-tree.unavailable")} className="shrink-0 text-ink-3"><Icon name="warning" size={11} /><span className="sr-only">{t("workspace-tree.unavailable")}</span></span>}
        </span>
      }
      folded={folded}
      onToggle={toggle}
      onMenu={target && ((at, el) => actions.onWorkspaceMenu!(target, el, at))}
      right={right}
    >
      {flat ? <WindowedRows items={lone!.sessions} holds={(s) => rowKey(s) === activeKey} render={row} /> : tree.worktrees.map((w) => <RepoWorktreeRows key={w.key} w={w} repo={tree.name} row={row} activeKey={activeKey} go={go} selected={selected} {...actions} />)}
      {conversationRows}
    </Section>
  );
}

/** Unplaced Assistant conversations stay in the lens, with the same row renderer and a link to every chat. */
export function OtherConversationsSection({ conversations, renderConversation, activeKey, arrangeConversationDown, preloadConversationArrange }: { conversations: readonly Session[]; renderConversation: (s: Session) => React.ReactElement; activeKey: string } & ConversationArrangeProps) {
  const [folded, toggle] = useFolded("code-projects-other", false, { holds: conversations.some((c) => activeKey === `j:${c.session_id}`) });
  if (!conversations.length) return null;
  const count = <HiddenConversationUnread conversations={conversations} show={folded} />;
  return (
    <Section
      title={<span className="flex min-w-0 items-center gap-1.5"><Icon name="chat" size={12} stroke={2} className="shrink-0 text-ink-3" /><span className="truncate">{t("sidebar.code_project_other")}</span></span>}
      folded={folded}
      onToggle={toggle}
      right={<span className="flex items-center gap-1">{count}<InfoTip name={t("sidebar.code_project_other")} text={t("sidebar.code_project_other_help")} /></span>}
    >
      <div data-code-project-other {...conversationArrangeProps({ arrangeConversationDown, preloadConversationArrange })}>
        <WindowedRows items={conversations} holds={(c) => activeKey === `j:${c.session_id}`} render={renderConversation} />
      </div>
    </Section>
  );
}

/** One working tree's agents under its own folding row: the main checkout wears a home mark, and only a known non-main
 *  worktree names its kind. Catalog folders and unknown `is_main` stay unmarked; legacy paths keep their inference.
 *  Orca child worktrees have their own remembered, initially expanded chip after the parent's agents. */
function RepoWorktreeRows({ w, repo, row, activeKey, go, selected, ...actions }: { w: RepoWorktree; repo: string; row: (s: Session) => React.ReactElement; activeKey: string; go: GoFn; selected?: string } & WorkspaceTreeActions) {
  const [folded, toggle] = useFolded(w.key, w.sessions.length === 0 && w.children.length === 0, { follow: true, holds: holdsRow(w.navigationTree ?? w.tree, activeKey) || w.children.some((child) => holdsWorkspace(child, selected)) });
  const descendants = w.navigationTree ? w.children.flatMap((c) => c.navigationTree ?? c.tree) : w.tree.slice(w.sessions.length);
  const [childrenFolded, toggleChildren] = useFolded(`${w.key}/children`, false, { holds: holdsRow(descendants, activeKey) || w.children.some((child) => holdsWorkspace(child, selected)) });
  const selectedRow = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const row = selectedRow.current;
    if (selected !== w.key || !row || row.closest("[inert]") || !row.getClientRects().length) return;
    row.scrollIntoView?.({ block: "nearest" });
  }, [selected, w.key]);
  const mutes = useStore((st) => st.mutes);
  const heldOrder = useHeldSeenOrder();
  const running = w.sessions.filter((s) => !isQuiet(s, mutes, heldOrder)).length;
  const title = [w.workspace?.project_name, w.name, w.branch, w.path, w.workspace?.source].filter(Boolean).join(" · ");
  const label = <><span className="min-w-0 truncate">{w.name}</span>{w.workspace?.project_name && w.workspace.project_name !== repo && <span className="min-w-0 max-w-24 truncate text-ink-3">{w.workspace.project_name}</span>}</>;
  const showWorktreeKind = !w.main && (!w.workspace || (w.workspace.is_main === false && w.workspace.workspace_kind !== "folder"));
  return (
    <div ref={selectedRow} className="mt-px" data-workspace-key={w.workspace ? w.key : undefined}>
      <div className={cx("group/sec relative z-10 flex w-full min-w-0 items-center gap-1.5 whitespace-nowrap rounded-control py-1 pl-3 pr-2 text-left text-[11.5px] text-ink-2 hover:bg-hover", selected === w.key && "bg-hover")} {...(w.target && actions.onWorkspaceMenu ? contextMenuProps((at, anchor) => actions.onWorkspaceMenu!(w.target!, anchor, at)) : {})}>
        <button type="button" aria-label={t("workspace-tree.disclosure", { name: w.name })} aria-expanded={!folded} onClick={toggle} className="touch-hit relative flex min-h-7 shrink-0 items-center [@media(pointer:coarse)]:min-h-11">
          <SidebarFoldChevron open={!folded} size={9} className="shrink-0 text-ink-3 opacity-80 transition-transform" />
        </button>
        {w.main ? <Icon name="home" size={11} stroke={2} className="shrink-0 text-ink-3" /> : showWorktreeKind ? (
          <span className="flex shrink-0 items-center gap-1 text-ink-3">
            <Icon name="branch" size={11} stroke={2} className="shrink-0" />
            <span>{t("workspace-tree.worktree_kind")}</span>
          </span>
        ) : null}
        <SpaceMarks pinned={workspacePin(w.workspace) !== undefined} muted={false} />
        <button type="button" title={title} aria-pressed={selected === w.key} aria-expanded={!folded} onClick={() => { if (w.target) actions.onSelectWorkspace?.(w.target); toggle(); }} className="flex min-h-7 min-w-0 flex-1 items-center gap-1.5 text-left hover:text-ink [@media(pointer:coarse)]:min-h-11">{label}</button>
        {w.workspace?.available === false && <Icon name="warning" size={11} className="shrink-0 text-ink-3" aria-label={t("workspace-tree.unavailable")} />}
        <span className="ml-auto shrink-0 text-[10.5px] text-ink-3 tabular-nums">{running > 0 ? t("sidebar.worktree_agents", { count: w.sessions.length }) : t("sidebar.idle")}</span>
        {w.target && actions.onWorkspaceMenu && <button type="button" data-row-menu aria-label={t("workspace-tree.actions", { name: w.name })} aria-haspopup="menu" onClick={(e) => actions.onWorkspaceMenu!(w.target!, e.currentTarget)} className="touch-hit relative flex size-5 shrink-0 items-center justify-center rounded-control text-ink-3 hover:bg-hover-2 focus-visible:text-ink [@media(hover:none)]:size-8"><Icon name="more" size={12} /></button>}
      </div>
      <Collapse open={!folded} sidebarFold>
        <div inert={folded || undefined}>
          <div className="flex flex-col gap-px pl-2"><WindowedRows items={w.sessions} holds={(s) => rowKey(s) === activeKey} render={row} /></div>
          {w.children.length > 0 && (
            <>
              <RepoChildToggle count={w.children.length} counts={w.childStates} folded={childrenFolded} onToggle={toggleChildren} />
              <Collapse open={!childrenFolded} sidebarFold>
                <div className="ml-3.5 flex w-[calc(100%-0.875rem)] flex-col gap-px" inert={childrenFolded || undefined}>
                  {w.children.map((c) => <RepoWorktreeRows key={c.key} w={c} repo={repo} row={row} activeKey={activeKey} go={go} selected={selected} {...actions} />)}
                </div>
              </Collapse>
            </>
          )}
        </div>
      </Collapse>
    </div>
  );
}

/** Orca's child-workspace chip: one status per direct child, summarized from that child's whole subtree. */
function RepoChildToggle({ count, counts, folded, onToggle }: { count: number; counts: ChildStates; folded: boolean; onToggle: () => void }) {
  const descriptionId = useId();
  const parts = (["needs_you", "working", "done"] as const).filter((k) => counts[k] > 0);
  const description = parts.map((k) => stateCount(k, counts[k])).join(t("sidebar.list_separator"));
  const action = t(folded ? "sidebar.show_child_workspaces" : "sidebar.hide_child_workspaces", { count });
  return (
    <div className="@container relative mt-1 flex min-w-0 justify-start pl-7">
      <button
        type="button"
        aria-expanded={!folded}
        aria-label={action}
        aria-describedby={description ? descriptionId : undefined}
        title={description ? `${action}\n${description}` : action}
        onClick={(e) => {
          e.preventDefault();
          e.stopPropagation();
          onToggle();
        }}
        className="relative z-10 flex min-h-4 max-w-full items-center whitespace-nowrap rounded-[4px] border border-line bg-surface px-0.5 text-[10px] leading-none text-ink-3 shadow-hairline transition-colors hover:bg-hover hover:text-ink-2 focus-visible:bg-hover focus-visible:ring-2 focus-visible:ring-canvas"
      >
        <span className="inline-flex min-w-0 max-w-full flex-wrap items-center gap-x-1 gap-y-0.5 py-0.5">
          <span className="inline-flex shrink-0 items-center gap-1">
            <Icon name="workflow" size={10} stroke={2.2} className="shrink-0" />
            <span className={cx("tabular-nums", parts.length > 0 && "hidden @min-[13rem]:inline")}>{t("sidebar.child_worktree_count", { count })}</span>
            {parts.length > 0 && <span className="tabular-nums @min-[13rem]:hidden">{count}</span>}
          </span>
          <span className="inline-flex min-w-0 max-w-full items-center gap-0.5">
            {parts.length > 0 && (
              <span className="inline-flex min-w-0 flex-wrap items-center gap-0.5 border-l border-line pl-1 text-ink-3 @max-[13rem]:pl-0.5">
                {parts.map((k) => (
                  <span key={k} aria-hidden className="inline-flex shrink-0 items-center gap-0.5 tabular-nums @max-[13rem]:gap-0">
                    <StatusMark state={k === "done" ? "unread" : k} size="sm" label={false} />
                    {counts[k]}
                  </span>
                ))}
              </span>
            )}
            <SidebarFoldChevron open={!folded} className="size-2.5 shrink-0 text-ink-3 transition-transform motion-reduce:transition-none" />
          </span>
        </span>
      </button>
      {description && <span id={descriptionId} className="sr-only">{description}</span>}
    </div>
  );
}

export function SpaceSection({ sp, machineName, shells, online = true, reg, hover, activeKey, go, pinned, muted, onMenu, onRowMenu, onNodeMenu, onNavigate }: { sp: Space; machineName?: string; shells?: TermSpace[]; online?: boolean; reg: RegFn; hover: (k: string | null) => void; activeKey: string; go: GoFn; pinned: boolean; muted: boolean; onMenu: SpaceMenuFn; onRowMenu: RowMenuFn; onNodeMenu?: NodeMenuFn; onNavigate?: () => void }) {
  const mutes = useStore((st) => st.mutes);
  const heldOrder = useHeldSeenOrder();
  const allIdle = sp.sessions.every((s) => isQuiet(s, mutes, heldOrder));
  const hasShells = Boolean(shells && shells.length > 0);
  const [folded, toggle] = useFolded(`space:${sp.key}`, allIdle && !hasShells && sp.sessions.length > 3, { holds: holdsRow(sp.sessions, activeKey) || holdsShell(shells, sp.machineId, activeKey) });

  return (
    <Section
      folded={folded}
      onToggle={toggle}
      onMenu={(at, el) => onMenu(sp, el, at, { folded, toggle })}
      title={
        <span className="flex items-center gap-1.5">
          <span className="truncate normal-case tracking-normal text-[11.5px] text-ink-2">{spaceGroupLabel(sp)}</span>
          <SpaceMarks pinned={pinned} muted={muted} />
          {machineName && <span className="truncate normal-case tracking-normal text-[11px] font-normal text-ink-3">{machineName}</span>}
        </span>
      }
      right={
        <>
          <span className={cx("flex items-center gap-1", MENU_STEP_ASIDE, MENU_TOUCH_ROOM)}>
            <SpaceTodoTag sp={sp} onNavigate={onNavigate} />
            <span className={MENU_HIDES}><SessionTally sessions={sp.sessions} folded={folded} /></span>
          </span>
          <SpaceMenuButton sp={sp} onMenu={onMenu} />
        </>
      }
    >
      <WindowedRows items={sp.sessions} holds={(s) => rowKey(s) === activeKey} render={(s) => (
        <SessionRow key={s.session_id} s={s} k={`s:${s.machine_id}/${s.session_id}`} reg={reg} hover={hover} active={activeKey === `s:${s.machine_id}/${s.session_id}`} to={{ name: "session", mid: s.machine_id, sid: s.session_id }} go={go} tab showTodoTag onMenu={onRowMenu} />
      )} />
      {hasShells && shells && <ShellPaneRows mid={sp.machineId} online={online} spaces={shells} reg={reg} hover={hover} activeKey={activeKey} go={go} onNodeMenu={onNodeMenu} />}
    </Section>
  );
}

/** A workspace group in "By project" that currently holds active shell tabs and no Agent sessions; also a computer's
 *  My terminals (its home space, `sp.home`), at the top of the list (its fold kept by the computer, not the label). */
export function ShellSpaceSection({ mid, online, sp, machineName, reg, hover, activeKey, go, onNodeMenu }: { mid: string; online: boolean; sp: TermSpace; machineName?: string; reg: RegFn; hover: (k: string | null) => void; activeKey: string; go: GoFn; onNodeMenu?: NodeMenuFn }) {
  const count = shellCountOf([sp]);
  const [folded, toggle] = useFolded(sp.home ? `home:${mid}` : `space:${mid}/${sp.label}`, false, { holds: holdsShell([sp], mid, activeKey) });
  return (
    <Section
      folded={folded}
      onToggle={toggle}
      onMenu={onNodeMenu ? (at) => onNodeMenu(termSpaceNode(mid, sp, online, { fold: { folded, toggle } }), at, t("sidebar.space_named", { name: sp.label })) : undefined}
      title={
        <span className="flex items-center gap-1.5">
          <span className="truncate normal-case tracking-normal text-submeta text-ink-2">{sp.label}</span>
          {machineName && <span className="truncate normal-case tracking-normal text-submeta font-normal text-ink-3">{machineName}</span>}
        </span>
      }
      right={count > 1 && <GroupCount n={count} label={t("sidebar.pane_count", { count })} />}
    >
      <ShellPaneRows mid={mid} online={online} spaces={[sp]} reg={reg} hover={hover} activeKey={activeKey} go={go} onNodeMenu={onNodeMenu} />
    </Section>
  );
}

function SpaceMarks({ pinned, muted }: { pinned: boolean; muted: boolean }) {
  return (
    <>
      {pinned && <span title={t("sidebar.pinned")} className="shrink-0 text-accent"><Icon name="pin" size={10} stroke={2.2} /><span className="sr-only">{t("sidebar.pinned")}</span></span>}
      {muted && <span title={t("sidebar.muted")} className="shrink-0 text-ink-3"><Icon name="bellOff" size={10} stroke={2.2} /><span className="sr-only">{t("sidebar.muted")}</span></span>}
    </>
  );
}

// The todo a space hangs on (docs/assistant/todos.md), when the hub supports both: a tag that opens it.
function SpaceTodoTag({ sp, onNavigate }: { sp: Space; onNavigate?: () => void }) {
  const todos = useStore((st) => st.todos);
  const todosSupported = useStore((st) => st.todosSupported);
  const todosLoaded = useStore((st) => st.todosLoaded);
  const spacesSupported = useStore((st) => st.spacesSupported);
  const supportSpaces = todosLoaded && todosSupported !== false && spacesSupported !== false;
  const linkedTodo = supportSpaces ? findTodoForSpace(todos, sp.machineId, sp.name) : undefined;
  if (!linkedTodo) return null;
  return (
    <button
      type="button"
      onClick={(e) => {
        e.stopPropagation();
        openTodoFromTag(linkedTodo.id, navigate, onNavigate);
      }}
      className="relative z-10 flex shrink-0 items-center justify-center rounded bg-hover px-1 py-0.5 text-ink-3 hover:bg-hover-2 hover:text-ink transition-colors cursor-pointer"
      title={t("sidebar.todo_tag", { title: linkedTodo.title })}
      aria-label={t("sidebar.todo_tag", { title: linkedTodo.title })}
    >
      <Icon name="todo" size={10} stroke={2} />
    </button>
  );
}

// A header row's ⋯ lies over the row's right end, or left of a TreeBlock's fold chevron, which stays (absolute, so it
// reserves no width and every row's count keeps the same right edge). With a pointer it shows on hover or keyboard
// focus and the count under it hides (MENU_HIDES), or steps aside with whatever sits beside it (MENU_STEP_ASIDE); on a
// touch screen it is always there and the count keeps room for it (MENU_TOUCH_ROOM).
// (Written out in full: Tailwind finds class names by scanning the source for them.)
const MENU_HIDES = "group-hover/sec:invisible group-has-[[data-row-menu]:focus-visible]/sec:invisible";
const MENU_STEP_ASIDE = "group-hover/sec:-translate-x-5 group-has-[[data-row-menu]:focus-visible]/sec:-translate-x-5";
const MENU_TOUCH_ROOM = "[@media(hover:none)]:mr-9";

// A heading's ⋯ for what the heading stands for (a space By project, a lone workspace By repo): on hover with a pointer,
// always on a touch screen.
export function HeadingMenuButton({ label, title = label, onOpen, add, beside }: { label: string; title?: string; onOpen: (anchor: HTMLElement) => void; /** A "+" before the ⋯ (the phone's space row: New agent there), shown with it on hover; touch screens use the ⋯'s New agent. */ add?: { label: string; onClick: () => void }; /** Left of the heading's fold chevron, which stays (TreeBlock), over the count it hides; else over the row's end. */ beside?: boolean }) {
  return (
    <span className={cx("absolute top-1/2 z-10 flex -translate-y-1/2 items-center gap-0.5", beside ? "right-7" : "right-2")}>
      {add && (
        <button
          type="button"
          aria-label={add.label}
          title={add.label}
          onClick={add.onClick}
          // beside the chevron, over the end of a title longer than the count it covers: on the sidebar's own ground
          className={cx("touch-hit relative flex size-5 items-center justify-center rounded-[5px] text-ink-3 opacity-0 transition-opacity duration-150 group-hover/sec:opacity-100 hover:bg-hover-2 hover:text-ink focus-visible:opacity-100 [@media(hover:none)]:hidden", beside && "bg-canvas")}
        >
          <Icon name="plus" size={12} stroke={2} />
        </button>
      )}
      <button
        type="button"
        data-row-menu
        aria-label={label}
        aria-haspopup="menu"
        title={title}
        onClick={(e) => onOpen(e.currentTarget)}
        className={cx("touch-hit relative flex size-5 items-center justify-center rounded-[5px] text-ink-3 opacity-0 transition-opacity duration-150 group-hover/sec:opacity-100 hover:bg-hover-2 hover:text-ink focus-visible:opacity-100 [@media(hover:none)]:size-8 [@media(hover:none)]:opacity-100", beside && "bg-canvas")}
      >
        <Icon name="more" size={12} />
      </button>
    </span>
  );
}

// A space's ⋯ (rename, pin, mute, mark seen, link a todo).
function SpaceMenuButton({ sp, onMenu, add, beside }: { sp: Space; onMenu: (sp: Space, anchor: HTMLElement) => void; add?: () => void; beside?: boolean }) {
  return <HeadingMenuButton label={t("sidebar.space_actions_named", { name: spaceGroupLabel(sp) })} title={t("sidebar.space_actions")} onOpen={(el) => onMenu(sp, el)} add={add && { label: t("sidebar.new_agent"), onClick: add }} beside={beside} />;
}

export type SpaceMenuFn = (sp: Space, anchor: HTMLElement, at?: MenuAt, fold?: MenuNode["fold"]) => void;
type TreeProps = { machines: Machine[]; reg: RegFn; hover: (k: string | null) => void; activeKey: string; go: GoFn; mutes: AgentMutes; onSpaceMenu: SpaceMenuFn; onRowMenu: RowMenuFn; onNodeMenu: NodeMenuFn; onNavigate?: () => void; /** The pointer over the list or focus in it (#11801): what is busy and what idle keeps its members. */ held?: boolean; /** The last list, drawn until the hub answers (lib/agents-snapshot.ts): nothing in it starts anything. */ stale?: boolean };

/** `items` split into busy and quiet, each keeping the side it was on while `held` (the pointer over the list or focus
 *  in it, #11801), so a space or a row does not jump into or out of a fold under the pointer; worked out again once
 *  released. One met for the first time while held is placed by `quiet`. */
function useHeldSplit<T>(items: readonly T[], keyOf: (x: T) => string, quiet: (x: T) => boolean, held: boolean): { busy: T[]; idle: T[] } {
  const last = useRef(new Map<string, boolean>());
  const side = items.map((x) => {
    const k = keyOf(x);
    return [x, held && last.current.has(k) ? last.current.get(k)! : quiet(x)] as const;
  });
  if (!held) last.current = new Map(side.map(([x, q]) => [keyOf(x), q]));
  return { busy: side.filter(([, q]) => !q).map(([x]) => x), idle: side.filter(([, q]) => q).map(([x]) => x) };
}

// "By machine" (lib/herdr-tree.ts): one machine as herdr lays it out, its workspaces (unifying active non-Agent shell
// tabs alongside Agent sessions under their owning workspace), then "Other". A machine that is away starts folded;
// its agents are under "Recent (not running)".
export function MachineSection({ m, shells, bare, ...p }: { m: HerdrMachine; shells?: TermSpace[]; /** Its tab is chosen (the machine tabs over the list): its workspaces alone, no heading, never folded. */ bare?: boolean } & TreeProps) {
  const online = m.machine.online;
  const { matched, unmatched } = useMemo(() => matchShellsToSpaces(m.machine.id, m.spaces, shells ?? []), [m.machine.id, m.spaces, shells]);
  const hasShells = Boolean(shells && shells.length > 0);
  const [folded, toggle] = useFolded(m.foldKey, !online, { holds: holdsRow(m.sessions, p.activeKey) || holdsShell(shells, m.machine.id, p.activeKey) });
  const name = machineWithHub(m.machine.id, p.machines);
  // a workspace where nothing goes on (every agent quiet, not pinned, no shell) is listed under Idle spaces
  const mutes = useStore((st) => st.mutes);
  const heldOrder = useHeldSeenOrder();
  const isIdle = (sp: HerdrSpace) => !sp.pinned && sp.tree.length > 0 && !matched.get(sp.key)?.length && sp.tree.every((x) => isQuiet(x, mutes, heldOrder));
  const { busy, idle: quiet } = useHeldSplit(m.spaces, (sp) => sp.key, isIdle, Boolean(p.held));
  const body = (
    <div className="flex flex-col gap-px" inert={(!bare && folded) || undefined}>
      {m.ats.length > 0 && <AtsSidebarSessions rows={m.ats} {...p} />}
      <WindowedRows items={busy} holds={(sp) => holdsRow(sp.tree, p.activeKey) || holdsSpaceShells(sp, matched, p.activeKey)} render={(sp) => <WorkspaceBlock key={sp.key} sp={sp} online={online} shellsBySpace={matched} foldIdle {...p} />} />
      {unmatched.map((ts) => <ShellWorkspaceBlock key={`${ts.host}/${ts.id}`} mid={m.machine.id} online={online} sp={ts} {...p} />)}
      {m.other.length > 0 && (
        // "Other": the machine's agents outside any workspace (Codex threads, runtimes without spaces)
        <TreeBlock foldKey={m.otherFoldKey} sessions={m.other} activeKey={p.activeKey} title={<span className="min-w-0 truncate font-medium">{t("sidebar.other")}</span>} right={(folded) => <SessionTally sessions={m.other} folded={folded} />}>
          <IdleSplit foldKey={m.otherFoldKey} items={m.other} {...p} />
        </TreeBlock>
      )}
      {!m.sessions.length && !hasShells && <p className="truncate px-3 py-1 text-[12px] text-ink-3">{online ? t("sidebar.none_running") : t("sidebar.agents_in_recent")}</p>}
      {quiet.length > 0 && (
        // the workspaces with nothing going on, one folded row at the machine's foot (the phone's Idle Spaces): the
        // list reads as what needs a look; it opens by itself while it holds the open row
        <TreeBlock foldKey={`${m.foldKey}/idle`} visit sessions={quiet.flatMap((sp) => sp.tree)} activeKey={p.activeKey} muted
          title={<span className="min-w-0 truncate">{t("sidebar.idle_spaces", { count: quiet.length })}</span>}
          right={() => <GroupCount n={quiet.reduce((n, sp) => n + sp.tree.length, 0)} label={t("sidebar.agent_count", { count: quiet.reduce((n, sp) => n + sp.tree.length, 0) })} />}>
          {quiet.map((sp) => <WorkspaceBlock key={sp.key} sp={sp} online={online} shellsBySpace={matched} {...p} />)}
        </TreeBlock>
      )}
    </div>
  );
  if (bare) return body;
  return (
    // the list's top level, a size above the workspaces under it as the phone's compact list draws it: the computer's
    // mark in a tile, its name, its states on the right and the chevron at the end; machines stand well apart
    <SidebarGroup className="mt-5" heading={
      <div className="group/sec flex items-center gap-2 px-2 pb-0.5 [@media(hover:none)]:pr-11" {...contextMenuProps((at) => p.onNodeMenu(machineNode(m.machine, { fold: { folded, toggle } }), at, name))}>
        <button type="button" aria-expanded={!folded} onClick={toggle} className="relative z-10 flex min-h-8 min-w-0 flex-1 items-center gap-2 whitespace-nowrap text-left [@media(pointer:coarse)]:min-h-11">
          <span aria-hidden className={cx("flex size-5 shrink-0 items-center justify-center rounded-[6px] bg-hover-2", online ? "text-ink" : "text-ink-3")}><Icon name="machine" size={12} stroke={2} /></span>
          <span className={cx("min-w-0 truncate text-card-title font-semibold", online ? "text-ink" : "text-ink-3")}>{machineWithHub(m.machine.id, p.machines)}</span>
          <span className="sr-only">{online ? t("sidebar.online") : neverConnected(m.machine) ? t("sidebar.not_connected_yet") : t("sidebar.offline")}</span>
        </button>
        {!online ? (
          <span className="shrink-0 text-[10.5px] whitespace-nowrap text-ink-3">{neverConnected(m.machine) ? t("sidebar.not_connected_yet") : t("sidebar.offline")}</span>
        ) : (
          <SessionTally sessions={m.sessions} folded={folded} />
        )}
        <FoldChevron folded={folded} toggle={toggle} />
      </div>
      }>
      <Collapse open={!folded} sidebarFold unclipped>
        {body}
      </Collapse>
    </SidebarGroup>
  );
}

export function AtsSidebarSessions({ rows, machine, reg, hover, activeKey, go, onRowMenu }: Pick<TreeProps, "reg" | "hover" | "activeKey" | "go" | "onRowMenu"> & { rows: Session[]; machine?: string }) {
  return <AtsSessionGroup foldKey={`ats:${rows[0]?.machine_id}`} rows={rows} sessionOf={(s) => s} identity={rowKey} isOpen={(s) => rowKey(s) === activeKey} machine={machine}
    renderRow={(s) => <SessionRow s={s} k={rowKey(s)} reg={reg} hover={hover} active={rowKey(s) === activeKey} to={{ name: "session", mid: s.machine_id, sid: s.session_id }} go={go} onMenu={onRowMenu} />} />;
}

// A workspace or "Other" in the tree: its title row folds what is under it, the fold kept by machine/space name.
// The workspace's name a step under the machine's and in the rows' colour, bold as the phone's headline; its states are
// the counts on the right (no mark before the name), the chevron at the end; its rows sit right under it, not indented:
// the size, the weight and the room above say the level. `muted`: a quiet group's title (Idle spaces) in grey.
/** A group's Agents on one rounded fill a step off the sidebar (white in light, a shade up in dark), with no frame and no
 *  rules between the rows: the phone's grouped list, which tells the groups apart without the boxes a card draws. */
// Its corners are concentric with the rows' highlight inside it: the rows' 7 px radius plus its 4 px padding.
export { GROUP_FILL } from "./SidebarParts";
import { GROUP_FILL } from "./SidebarParts";
/** State cards are cards of their own: no fill around them, a little room between them. */
export const groupFill = (style: AgentRowStyle) => (style === "cards" ? "mt-1 flex flex-col gap-1.5" : GROUP_FILL);

function TreeBlock({ foldKey, sessions, activeKey, holdsExtra, title, right, children, onMenu, startFolded, visit, muted }: { foldKey: string; sessions: Session[]; activeKey: string; holdsExtra?: boolean; state?: AgentState; title: React.ReactNode; right: (folded: boolean) => React.ReactNode; children: React.ReactNode; onMenu?: (at: MenuAt, el: HTMLElement, fold: { folded: boolean; toggle: () => void }) => void; startFolded?: boolean; /** Folded each visit, opened for this one only (useVisitFold). */ visit?: boolean; muted?: boolean }) {
  const mutes = useStore((st) => st.mutes);
  const holds = holdsRow(sessions, activeKey) || Boolean(holdsExtra);
  const kept = useFolded(foldKey, startFolded ?? (sessions.length > 3 && sessions.every((s) => isQuiet(s, mutes))), { holds });
  const once = useVisitFold(foldKey, holds);
  const [folded, toggle] = visit ? once : kept;
  const rowStyle = useAgentRowStyle();
  return (
    <div className={muted ? "mt-2" : "mt-3"}>
      {/* the title starts where the rows' marks do, inside the fill */}
      <div className={cx("group/sec relative flex items-center gap-1 pr-2", muted ? "pl-2" : "pl-3")} {...(onMenu ? contextMenuProps((at, el) => onMenu(at, el, { folded, toggle })) : {})}>
        <button type="button" aria-expanded={!folded} onClick={toggle} className={cx("relative z-10 flex min-h-7 min-w-0 flex-1 items-center gap-1.5 whitespace-nowrap text-left text-meta [@media(pointer:coarse)]:min-h-11", muted ? "font-medium text-ink-3 hover:text-ink-2" : "font-semibold text-ink")}>
          {title}
        </button>
        {right(folded)}
        <FoldChevron folded={folded} toggle={toggle} />
      </div>
      <Collapse open={!folded} sidebarFold>
        {/* Idle spaces holds workspaces, each on its own fill: no fill around them */}
        <InGroupFill.Provider value={!muted && rowStyle !== "cards"}>
          <div className={muted ? "flex flex-col gap-px" : groupFill(rowStyle)} inert={folded || undefined}>{children}</div>
        </InGroupFill.Provider>
      </Collapse>
    </div>
  );
}

/** A group heading's fold chevron at its end (the title itself folds too): down open, right folded. It never gives way:
 *  a heading's + and ⋯ show left of it (HeadingMenuButton `beside`; the owner, 2026-12-02: a fold that vanished under
 *  the pointer read as gone). */
function FoldChevron({ folded, toggle }: { folded: boolean; toggle: () => void }) {
  return (
    <button type="button" tabIndex={-1} aria-hidden onClick={toggle} className="relative z-10 flex size-5 shrink-0 items-center justify-center text-ink-3 hover:text-ink-2">
      <SidebarFoldChevron open={!folded} size={11} stroke={2.2} />
    </button>
  );
}

// Idle rows and Idle spaces start folded, as the phone's list (iOS ChatsView expandedIdle, expandedQuiet); one opened or
// folded by hand stays so in this browser, across reloads (the owner, 2026-12-02: kept here, not synced, as every
// fold is). Holding the open row opens it. A blocked store keeps the choice for this visit.
const visitFolds = new Map<string, boolean>();
const IDLE_FOLD = "fold:idle:";
function readVisitFold(key: string): boolean | undefined {
  if (visitFolds.has(key)) return visitFolds.get(key);
  try {
    const v = storedValue(IDLE_FOLD + key);
    return v === null ? undefined : v === "1";
  } catch {
    return undefined;
  }
}
function useVisitFold(key: string, holds: boolean): [boolean, () => void] {
  const locateGen = useContext(LocateGeneration);
  const [open, setOpen] = useState(() => readVisitFold(key));
  const [revealed, setRevealed] = useState(false);
  const [held, setHeld] = useState(holds);
  const [seenLocate, setSeenLocate] = useState(locateGen);
  if (held !== holds) {
    setHeld(holds);
    setSeenLocate(locateGen);
    if (holds) setRevealed(true);
  } else if (seenLocate !== locateGen) {
    setSeenLocate(locateGen);
    if (holds) setRevealed(true);
  }
  const folded = !revealed && (open === undefined ? !holds : !open);
  const toggle = () => {
    visitFolds.set(key, folded);
    try {
      storeValue(IDLE_FOLD + key, folded ? "1" : "0");
    } catch {
      // storage full or blocked: this visit keeps it
    }
    setOpen(folded);
    setRevealed(false);
  };
  return [folded, toggle];
}

type TreeItem = HerdrTab | Session;
const itemSessions = (x: TreeItem) => ("lead" in x ? x.sessions : [x]);

// A busy space's rows: those with something going on, then the idle ones behind one line, "3 more idle" and what they
// are (the phone's compact list, iOS AgentListOrder.stays); opened, the line folds them again. `off`: every row as is
// (a space under Idle spaces, already folded as a whole).
function IdleSplit({ foldKey, items, off, ...p }: { foldKey: string; items: TreeItem[]; off?: boolean } & TreeProps) {
  const mutes = useStore((st) => st.mutes);
  const heldOrder = useHeldSeenOrder();
  const quiet = (x: TreeItem) => !off && itemSessions(x).every((s) => isQuiet(s, mutes, heldOrder));
  const { busy, idle } = useHeldSplit(items, (x) => ("lead" in x ? x.key : `${x.machine_id}/${x.session_id}`), quiet, Boolean(p.held));
  const [folded, toggle] = useVisitFold(`${foldKey}/idle-rows`, idle.some((x) => holdsRow(itemSessions(x), p.activeKey)));
  const rows = (list: TreeItem[]) => (
    <WindowedRows<TreeItem>
      items={list}
      holds={(x) => holdsRow(itemSessions(x), p.activeKey)}
      render={(x) => ("lead" in x ? <TabRow key={x.key} t={x} {...p} /> : <TreeSessionRow key={x.session_id} s={x} {...p} />)}
    />
  );
  if (!idle.length) return rows(items);
  return (
    <>
      {busy.length > 0 && rows(busy)}
      {/* they fold with the sidebar's fold motion, as a group does: dropped at once, the list below jumped up (and at the
          list's end left a blank until the scroll caught up; the owner, 2026-12-02). With the line in one box, the 1 px
          between rows stays 1 px open or folded. */}
      <div className="flex flex-col">
        <Collapse open={!folded} sidebarFold>
          <div className="flex flex-col gap-px pb-px" inert={folded || undefined}>{rows(idle)}</div>
        </Collapse>
        <button type="button" aria-expanded={!folded} onClick={toggle} data-idle-fold className="flex min-w-0 items-center gap-2 rounded-row px-2 sidebar-row text-left text-label text-ink-3 hover:bg-hover hover:text-ink-2 [@media(pointer:coarse)]:min-h-11">
          <Icon name="unfold" size={12} stroke={2.2} className="shrink-0" />
          <span className="shrink-0">{folded ? t("sidebar.more_idle", { count: idle.length }) : t("sidebar.hide_idle", { count: idle.length })}</span>
          {folded && <span className="min-w-0 truncate opacity-80">{idle.slice(0, 6).map((x) => sessionTitle("lead" in x ? x.lead : x)).join(" · ")}</span>}
        </button>
      </div>
    </>
  );
}

function WorkspaceBlock({ sp, online, shellsBySpace, foldIdle, ...p }: { sp: HerdrSpace; online: boolean; shellsBySpace?: Map<string, TermSpace[]>; /** A busy space: its idle rows fold (IdleSplit). */ foldIdle?: boolean } & TreeProps) {
  const tabs = sp.tabs.length;
  const wsShells = shellsBySpace?.get(sp.key);
  // New agent in this space: on its computer, in its folder (its terminal's, else where its agents work), as the ⋯ offers
  const cwd = wsShells?.find((x) => x.cwd)?.cwd ?? sp.sessions.find((x) => x.cwd)?.cwd;
  const add = online && cwd && !p.stale ? () => openNewAgent({ machineId: sp.machineId, cwd }) : undefined;
  return (
    <TreeBlock
      foldKey={sp.foldKey}
      sessions={sp.tree}
      activeKey={p.activeKey}
      holdsExtra={holdsSpaceShells(sp, shellsBySpace, p.activeKey)}
      state={sp.state}
      onMenu={(at, el, fold) => p.onSpaceMenu(sp, el, at, fold)}
      title={<><span className="min-w-0 truncate">{spaceGroupLabel(sp)}</span><SpaceMarks pinned={sp.pinned} muted={isSpaceMuted(sp, p.mutes)} /></>}
      right={(folded) => (
        <>
          <span className={cx("flex shrink-0 items-center gap-1", MENU_HIDES, MENU_TOUCH_ROOM)}>
            <SpaceTodoTag sp={sp} onNavigate={p.onNavigate} />
            {sp.children.length > 0 && <ChildSummary counts={sp.childStates} />}
            <span>
              {/* its states, as the machine's heading has them, under the + and ⋯ while they show (left of the chevron);
                  a workspace where nothing wants a look says its count of agents (a tab with several agents is one row, #2320) */}
              {hasFoldedCounts(foldedCounts(sp.tree)) ? <SessionTally sessions={sp.tree} folded={folded} /> : tabs > 0 && !sp.children.length && (
                <span title={t("sidebar.space_tally", { count: sp.sessions.length, tabs })} className="inline-block min-w-4 text-right text-[10.5px] text-ink-3 tabular-nums">{sp.sessions.length}<span className="sr-only"> {t("sidebar.agent_suffix", { count: sp.sessions.length })}</span></span>
              )}
            </span>
          </span>
          <SpaceMenuButton sp={sp} onMenu={p.onSpaceMenu} add={add} beside />
        </>
      )}
    >
      {/* a workspace with hundreds of tabs is drawn a part at a time, as the other groupings' long groups are */}
      <IdleSplit foldKey={sp.foldKey} items={sp.tabs.length && sp.loose.length ? [...sp.tabs, ...sp.loose] : sp.tabs.length ? sp.tabs : sp.loose} off={!foldIdle} {...p} />
      {wsShells && wsShells.length > 0 && <ShellPaneRows mid={sp.machineId} online={online} spaces={wsShells} reg={p.reg} hover={p.hover} activeKey={p.activeKey} go={p.go} onNodeMenu={p.onNodeMenu} />}
      {sp.children.length > 0 && <ChildSpaces sp={sp} online={online} shellsBySpace={shellsBySpace} {...p} />}
    </TreeBlock>
  );
}

// A space's child spaces (Orca's "N child spaces"), folded at first like Orca's sidebar: the parent's row already sums up
// what they are doing (ChildSummary), and the fold is kept by machine/space name like the space's own.
function ChildSpaces({ sp, online, shellsBySpace, ...p }: { sp: HerdrSpace; online: boolean; shellsBySpace?: Map<string, TermSpace[]> } & TreeProps) {
  // i18n-ignore: a stored fold key, not interface text
  const [folded, toggle] = useFolded(`${sp.foldKey}/子项`, true, { holds: holdsRow(sp.tree.slice(sp.sessions.length), p.activeKey) || sp.children.some((c) => holdsSpaceShells(c, shellsBySpace, p.activeKey)) });
  const n = sp.children.length;
  return (
    <div>
      <button type="button" aria-expanded={!folded} onClick={toggle} className="relative z-10 flex min-h-7 w-full min-w-0 items-center gap-1.5 pr-2 pl-2 text-left text-[11.5px] whitespace-nowrap text-ink-3 hover:text-ink [@media(pointer:coarse)]:min-h-11">
        <SidebarFoldChevron open={!folded} size={9} className="shrink-0 transition-transform" />
        <span className="min-w-0 flex-1 truncate">{t("sidebar.child_count", { count: n })}</span>
        {folded && <SessionTally sessions={sp.tree.slice(sp.sessions.length)} folded />}
      </button>
      <Collapse open={!folded} sidebarFold>
        <div className="flex flex-col gap-px" inert={folded || undefined}>
          {sp.children.map((c) => <WorkspaceBlock key={c.key} sp={c} online={online} shellsBySpace={shellsBySpace} {...p} />)}
        </div>
      </Collapse>
    </div>
  );
}

// What a parent space's children are doing, as Orca's parent row shows it: how many need you, work, are done.
function ChildSummary({ counts }: { counts: ChildStates }) {
  const parts = (["needs_you", "working", "done"] as const).filter((k) => counts[k] > 0);
  if (!parts.length) return null;
  return (
    <span title={t("sidebar.children_title", { list: parts.map((k) => stateCount(k, counts[k])).join(t("sidebar.list_separator")) })} className="flex items-center gap-1.5 text-[10.5px] text-ink-3 tabular-nums">
      {parts.map((k) => (
        <span key={k} className="flex items-center gap-0.5">
          <span aria-hidden className="flex"><StatusMark state={k === "done" ? "unread" : k} size="sm" /></span>
          {counts[k]}
          <span className="sr-only"> {t(`sidebar.child_sr_${k}`, { count: counts[k] })}</span>
        </span>
      ))}
    </span>
  );
}

function TreeSessionRow({ s, reg, hover, activeKey, go, onRowMenu }: { s: Session } & TreeProps) {
  const key = rowKey(s);
  return <SessionRow s={s} k={key} reg={reg} hover={hover} active={activeKey === key} to={{ name: "session", mid: s.machine_id, sid: s.session_id }} go={go} showTodoTag onMenu={onRowMenu} />;
}

/** The menu node of a tab of the sidebar's tree: its most urgent pane stands for it. */
function tabNode(t: HerdrTab, machines: Machine[]): MenuNode {
  const s = t.lead;
  return {
    kind: "tab",
    mid: s.machine_id,
    online: machines.find((m) => m.id === s.machine_id)?.online !== false,
    host: s.space_kind,
    label: s.slot_name,
    workspaceId: t.spaceId,
    tabId: t.slotId,
    paneId: s.pane_id,
    tabSessionId: s.session_id,
    cwd: s.cwd,
  };
}

// One herdr tab: `#N` (or its name) and what its most urgent pane is doing; it opens on that pane. A lead's workers are not
// among its panes (the hub folds them under the lead, lib/team.ts): they are in the lead's Team panel. A tab with one pane has that agent's ⋯, one with several the tab's own. A tab with several
// agents (#2320) opens up to them, in pane order: the "Lead" (the first pane, the others split from it) on top, its
// branches under it; the choice is kept per tab like the sidebar's other folds, and folded it is the one row it always was.
function TabRow({ t: tab, ...p }: { t: HerdrTab } & TreeProps) {
  const { reg, hover, activeKey, go, onRowMenu, onNodeMenu, machines } = p;
  const n = tab.sessions.length;
  const single = n === 1;
  // open at first: the point is to see which agents belong together (#2320); a tab folded by hand stays folded
  const [folded, toggle] = useFolded(tab.foldKey, false);
  const shut = single || folded;
  const open = tab.sessions.find((x) => rowKey(x) === activeKey);
  // opened up, the open agent's own row is the one lit; folded, the tab's row is, and the pane rows (still mounted
  // while the fold closes) register under no key, so the highlight and the scroll to the open row find the tab's
  const keys = tabRowKeys(`t:${tab.key}`, tab.sessions.map(rowKey), activeKey, shut);
  const k = keys.row;
  const to: Route = { name: "tab", mid: tab.lead.machine_id, space: tab.spaceId, slot: tab.slotId };
  // a tab with several panes has a menu of its own: rename, split, git, close it. One function per tab (a new one each
  // render would re-render the lead row on every push, SessionRow's memo); a click reads the tab as it is now.
  const latest = useRef({ tab, machines });
  useLayoutEffect(() => {
    latest.current = { tab, machines };
  });
  const onTabMenu = useCallback<RowMenuFn>(
    (_s, anchor, at) => {
      const { tab: now, machines: ms } = latest.current;
      onNodeMenu(tabNode(now, ms), at ?? { anchor }, t("sidebar.tab_named", { label: now.label || "" }).trim(), !at);
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps -- the tab is read from `latest`; its key names the tab
    [onNodeMenu, tab.key],
  );
  const row = (
    <SessionRow
      s={tab.lead}
      k={k}
      reg={reg}
      hover={hover}
      active={Boolean(open) && shut}
      to={to}
      go={go}
      // a long tab name stops at 40% of the line, truncated, so it never runs under the "N agents" button (endRoom) or
      // hides the agent's title, and a long title never hides it either (SessionRow)
      prefix={tab.label}
      prefixClass="min-w-0 truncate text-[11.5px] text-ink-3 tabular-nums"
      showTodoTag={single}
      onMenu={single ? onRowMenu : onTabMenu}
      menuLabel={single ? undefined : t("sidebar.tab_actions")}
      endRoom={!single}
    />
  );
  if (single) return row;
  return (
    <div>
      <div className="relative">
        {row}
        <button
          type="button"
          aria-expanded={!folded}
          aria-label={tab.label ? t("sidebar.tab_agents_named", { label: tab.label, count: n }) : t("sidebar.agent_count", { count: n })}
          title={folded ? t("sidebar.tab_expand") : t("sidebar.show_less")}
          onClick={toggle}
          // left of the tab's own ⋯ (24 px, 44 on touch), which sits at the row's end
          className="touch-hit absolute top-1/2 right-8 z-20 flex h-6 -translate-y-1/2 items-center gap-0.5 whitespace-nowrap rounded-[6px] pr-0.5 pl-1 text-[11px] text-ink-3 tabular-nums hover:bg-hover hover:text-ink-2 [@media(hover:none)]:right-11"
        >
          {t("sidebar.agent_count", { count: n })}
          <SidebarFoldChevron open={!folded} className="shrink-0 transition-transform" />
        </button>
      </div>
      <Collapse open={!folded} sidebarFold>
        <div className="flex flex-col gap-px sidebar-indent" inert={folded || undefined}>
          {tab.sessions.map((s, i) => {
            const key = rowKey(s);
            const branch = Boolean(tab.launcher) && s !== tab.launcher;
            const paneKey = keys.panes[i];
            const pane = (
              <SessionRow
                key={s.session_id}
                s={s}
                k={paneKey ?? key}
                reg={paneKey ? reg : unregistered}
                hover={hover}
                active={activeKey === key}
                to={paneRoute(s)}
                go={go}
                prefix={agentLabel(s)}
                prefixClass="min-w-0 truncate text-[11px] text-ink-3"
                host={s === tab.launcher ? t("sidebar.launcher") : undefined}
                showTodoTag
                onMenu={onRowMenu}
              />
            );
            // the branches hang off the "Lead" on a thin line
            return branch ? <div key={s.session_id} className="ml-[13px] border-l sidebar-guide pl-1">{pane}</div> : pane;
          })}
        </div>
      </Collapse>
    </div>
  );
}

function shellCountOf(spaces: readonly TermSpace[] | undefined): number {
  if (!spaces) return 0;
  return spaces.reduce((n, sp) => n + sp.tabs.reduce((m, tab) => m + tab.panes.length, 0), 0);
}

function holdsShell(spaces: readonly TermSpace[] | undefined, mid: string, activeKey: string): boolean {
  if (!spaces || !activeKey.startsWith(`term:${mid}/`)) return false;
  return spaces.some((sp) => sp.tabs.some((tab) => tab.panes.some((p) => `term:${mid}/${p.id}` === activeKey)));
}

function holdsSpaceShells(sp: HerdrSpace, shellsBySpace: Map<string, TermSpace[]> | undefined, activeKey: string): boolean {
  if (!shellsBySpace) return false;
  return holdsShell(shellsBySpace.get(sp.key), sp.machineId, activeKey) || sp.children.some((c) => holdsSpaceShells(c, shellsBySpace, activeKey));
}

function matchShellsToSpaces(mid: string, spaces: readonly HerdrSpace[], shells: readonly TermSpace[]): { matched: Map<string, TermSpace[]>; unmatched: TermSpace[] } {
  const byKey = new Map<string, HerdrSpace>();
  const byName = new Map<string, HerdrSpace>();
  const collect = (list: readonly HerdrSpace[]) => {
    for (const sp of list) {
      byKey.set(sp.key, sp);
      if (!byName.has(sp.name)) byName.set(sp.name, sp);
      if (sp.children.length > 0) collect(sp.children);
    }
  };
  collect(spaces);
  const matched = new Map<string, TermSpace[]>();
  const unmatched: TermSpace[] = [];
  for (const ts of shells) {
    const owner = byKey.get(`${mid}/${ts.host}:${ts.id}`) ?? byName.get(ts.label);
    if (owner) {
      const list = matched.get(owner.key);
      if (list) list.push(ts);
      else matched.set(owner.key, [ts]);
    } else {
      unmatched.push(ts);
    }
  }
  return { matched, unmatched };
}

/** Active non-Agent shell rows rendered inside their owning workspace group. */
function ShellPaneRows({ mid, online, spaces, reg, hover, activeKey, go, onNodeMenu }: { mid: string; online: boolean; spaces: readonly TermSpace[]; reg: RegFn; hover: (k: string | null) => void; activeKey: string; go: GoFn; onNodeMenu?: NodeMenuFn }) {
  return (
    <>
      {spaces.flatMap((sp) =>
        sp.tabs.flatMap((tab) =>
          tab.panes.map((p) => {
            const k = `term:${mid}/${p.id}`;
            const node = tab.panes.length === 1 ? termTabNode(mid, sp, tab, online) : termPaneNode(mid, sp, tab, p, online);
            return (
              <ShellRow
                key={k}
                k={k}
                reg={reg}
                hover={hover}
                active={activeKey === k}
                // a shell of My terminals opens on the Terminal page (/shell), the others in the standalone terminal
                to={sp.home ? { name: "shell", mid, id: p.id } : { name: "terminal", mid, id: p.id }}
                go={go}
                label={tab.panes.length > 1 ? `${tab.label} · ${p.title}` : p.title}
                title={p.detail ? `${p.title}\n${p.detail}` : p.title}
                menuLabel={t("sidebar.terminal_actions")}
                onMenu={onNodeMenu ? (at, _el, button) => onNodeMenu(node, at, tab.label, button) : undefined}
              />
            );
          }),
        ),
      )}
    </>
  );
}

/** A workspace under a machine that currently holds active shell tabs and no Agent sessions. */
function ShellWorkspaceBlock({ mid, online, sp, reg, hover, activeKey, go, onNodeMenu }: { mid: string; online: boolean; sp: TermSpace } & TreeProps) {
  const count = shellCountOf([sp]);
  return (
    <TreeBlock
      foldKey={`tree:${mid}/${sp.label}`}
      sessions={[]}
      activeKey={activeKey}
      holdsExtra={holdsShell([sp], mid, activeKey)}
      title={<span className="min-w-0 truncate font-medium">{sp.label}</span>}
      right={() => <GroupCount n={count} label={t("sidebar.pane_count", { count })} />}
      onMenu={(at, _el, fold) => onNodeMenu(termSpaceNode(mid, sp, online, { fold }), at, t("sidebar.space_named", { name: sp.label }))}
    >
      <ShellPaneRows mid={mid} online={online} spaces={[sp]} reg={reg} hover={hover} activeKey={activeKey} go={go} onNodeMenu={onNodeMenu} />
    </TreeBlock>
  );
}

// Agents outside any space (Codex sessions and the like): folds like a space, folded at first when it is long and
// nothing in it wants a look. The app lists them as a space of their machine.
export function LooseSection({ sessions, reg, hover, activeKey, go, onRowMenu }: { sessions: Session[]; reg: RegFn; hover: (k: string | null) => void; activeKey: string; go: GoFn; onRowMenu: RowMenuFn }) {
  const mutes = useStore((st) => st.mutes);
  const [folded, toggle] = useFolded("loose", sessions.every((s) => isQuiet(s, mutes)) && sessions.length > 3, { holds: holdsRow(sessions, activeKey) });
  return (
    <Section title={t("sidebar.other_agents")} folded={folded} onToggle={toggle} right={<SessionTally sessions={sessions} folded={folded} />}>
      <WindowedRows items={sessions} holds={(s) => rowKey(s) === activeKey} render={(s) => (
        <SessionRow key={s.session_id} s={s} k={`s:${s.machine_id}/${s.session_id}`} reg={reg} hover={hover} active={activeKey === `s:${s.machine_id}/${s.session_id}`} to={{ name: "session", mid: s.machine_id, sid: s.session_id }} go={go} onMenu={onRowMenu} />
      )} />
    </Section>
  );
}

// A group's states at a glance, open or folded, as the phone's group headings read: a mark and a count for each state
// that wants a look (needs you first, #3559), then the others as a grey one; a group where none does says its count.
export function SessionTally({ sessions }: { sessions: Session[]; folded?: boolean }) {
  const counts = foldedCounts(sessions);
  if (!hasFoldedCounts(counts)) return sessions.length > 1 ? <GroupCount n={sessions.length} label={t("sidebar.agent_count", { count: sessions.length })} /> : null;
  const rest = sessions.length - counts.needs_you - counts.working - counts.bg_waiting - counts.unread;
  return <StateTally counts={counts} rest={rest} />;
}

/** For a row that is there but hidden (a folded tab's panes): it registers nowhere. */
const unregistered: RegFn = () => () => {};
