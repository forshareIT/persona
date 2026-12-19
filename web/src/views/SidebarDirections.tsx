// A 常驻 row's disclosure in the sidebar (#4352): each leader row under Persona chats (#4610: its conversation's row with
// "Doing N · Needs you N") gets a chevron that folds open to the tasks the hub's direction tree lists under it (the one
// tree, lib/direction-tree.ts, the counts come from too), each task in its state word and opening its to-do, each task
// folding open to its agents, each agent to its own. Folded (the default, kept per leader on this device) the row is
// #4610's own. A leader the tree does not list (an older hub, a leader made a moment ago) keeps the plain row.
import { lazy, memo, Suspense, useEffect, useId, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { t } from "../i18n";
import type { SidebarDirectionEntry } from "../lib/direction-conversations";
import { directionCounts, type LeaderCounts } from "../lib/direction-names";
import { useDirectionSessionsOn } from "../lib/direction-sessions-gate";
import { useDirectionTree, type Direction, type DirectionFiledSession, type DirectionTree } from "../lib/direction-tree";
import { hasFoldedCounts } from "../lib/folded-counts";
import { useAgentSessions } from "../lib/sessions";
import {
  DIRECTIONS_FOLD_KEY,
  directionFoldedCounts,
  partitionVisibleDirections,
  useDirectionsMaxVisible,
} from "../lib/sidebar-directions";
import type { Session } from "../lib/types";
import { useFolded } from "../lib/use-folded";
import { Collapse, cx, SidebarFoldChevron } from "../ui/atoms";
import { Icon } from "../ui/icons";
import { StateTally } from "../ui/StatusMark";
import type { GoFn, RegFn } from "./SidebarParts";
import { SubHeading, unreadShown, useSidebarConversationsPlacement } from "./shell/navigation/SidebarRows";
import { NAV_CONVERSATION_DIRECTION_TODOS } from "./sidebar-placements";

// Loaded only when a row expands, keeping the cold first screen lean.
const SidebarDirectionContents = lazy(() => import("./SidebarDirectionContents"));

export { resolveSidebarDirections, sidebarConversations, type SidebarDirectionEntry } from "../lib/direction-conversations";

// Inline drop indicator style (matches PinnedRows in Sidebar.tsx so no new classes enter the first-screen stylesheet).
const DIRECTION_DRAG_MIME = "application/x-persona-direction";
const DIRECTION_DROP_LINE = {
  position: "absolute",
  left: 8,
  right: 8,
  height: 2,
  borderRadius: 1,
  background: "var(--color-accent)",
  zIndex: 2,
  pointerEvents: "none",
} as const;

type DirectionDrop = { from: string; over: string | null; after: boolean };
export type DirectionDragHeaderProps = {
  draggable: true;
  onDragStart: (e: React.DragEvent<HTMLElement>) => void;
  onDragEnd: () => void;
};
type DragHeaderProps = DirectionDragHeaderProps;

function reorderDirectionIds(ids: readonly string[], fromId: string, targetId: string, after: boolean): string[] {
  const next = [...ids];
  const fromIndex = next.indexOf(fromId);
  const targetIndex = next.indexOf(targetId);
  if (fromIndex < 0 || targetIndex < 0 || fromIndex === targetIndex) return next;
  next.splice(fromIndex, 1);
  const nextTargetIndex = next.indexOf(targetId);
  next.splice(after ? nextTargetIndex + 1 : nextTargetIndex, 0, fromId);
  return next;
}

type Props = {
  /** The direction's opaque id (its leader conversation's when it has one, never the external Agent's session id). */
  id: string;
  /** Its name as the row shows it, for the disclosure's label. */
  name: string;
  /** The row #4610 draws for it, or a render function receiving the disclosure control to embed inside its highlight container. */
  row: React.ReactNode | ((leading: React.ReactNode) => React.ReactNode);
  reg: RegFn;
  hover: (k: string | null) => void;
  go: GoFn;
  onNavigate?: () => void;
  /** Optional controlled direction tree for shell hosts; when omitted, reads the shared tree store. */
  directionTree?: DirectionTree | null;
  /** Optional controlled agent sessions for shell hosts; when omitted, reads the shared sessions store. */
  agentSessions?: readonly Session[];
  /** Optional controlled feature list for shell hosts/tests; when omitted, reads the hub store. */
  features?: readonly string[];
  /** Drag handlers bound strictly to the direction header row so expanded subtree rows cannot trigger a reorder. */
  dragHeaderProps?: DragHeaderProps;
  /** Reserve the leading disclosure slot even when this direction currently has no expandable tree node. */
  reserveSlot?: boolean;
  /** Filters out filed sessions already displayed in the top-level Pinned section of this sidebar container. */
  isHiddenFiledSession?: (filed: Pick<DirectionFiledSession, "machine_id" | "session_id" | "assistant">) => boolean;
};

/** A 常驻 row and, with the tree, its disclosure and its tasks. */
export function SidebarDirectionRow({ directionTree, ...p }: Props) {
  if (directionTree !== undefined) return <SidebarDirectionRowInner directionTree={directionTree} {...p} />;
  return <StoreSidebarDirectionRow {...p} />;
}

function StoreSidebarDirectionRow(p: Omit<Props, "directionTree">) {
  const directionTree = useDirectionTree();
  return <SidebarDirectionRowInner directionTree={directionTree ?? null} {...p} />;
}

function SidebarDirectionRowInner({ id, row, directionTree, agentSessions, dragHeaderProps, reserveSlot, ...p }: Omit<Props, "directionTree"> & { directionTree: DirectionTree | null }) {
  const node = useMemo(() => directionTree?.directions.find((d) => d.id === id && !d.secretary), [directionTree, id]);
  if (!node) {
    const content = typeof row === "function" ? row(reserveSlot ? CONVERSATION_SPACER : null) : row;
    return dragHeaderProps ? <div data-direction-drag-handle={id} {...dragHeaderProps}>{content}</div> : <>{content}</>;
  }
  return <DirectionTasks key={id} id={id} row={row} node={node} agentSessions={agentSessions} dragHeaderProps={dragHeaderProps} reserveSlot={reserveSlot} {...p} />;
}

type MainChatTasksProps = Pick<Props, "row" | "reg" | "hover" | "go" | "onNavigate" | "isHiddenFiledSession">;

function hasVisibleDirectionChildren(
  node: Direction | undefined,
  isHiddenFiledSession?: (filed: Pick<DirectionFiledSession, "machine_id" | "session_id" | "assistant">) => boolean,
): node is Direction {
  if (!node) return false;
  if (node.tasks?.length) return true;
  if (!node.sessions?.length) return false;
  return isHiddenFiledSession ? node.sessions.some((s) => !isHiddenFiledSession(s)) : true;
}

/** The wide sidebar's main chat can fold open its secretary tasks. */
export function SidebarMainChatTasks({ node, isHiddenFiledSession, ...p }: MainChatTasksProps & { node?: Direction }) {
  if (!hasVisibleDirectionChildren(node, isHiddenFiledSession)) return <>{drawRow(p.row, null)}</>;
  return <DirectionTasks key={node.id} id={node.id} name={t("sidebar.main_chat")} node={node} mode="main" isHiddenFiledSession={isHiddenFiledSession} {...p} />;
}

const CONVERSATION_SLOT = "sidebar-conversation-disclosure flex h-5 w-3 shrink-0 items-center justify-center [@media(pointer:coarse)]:h-11";
const CONVERSATION_SPACER = <span aria-hidden data-conversation-slot="spacer" className={cx(CONVERSATION_SLOT, "invisible")} />;

function drawRow(row: Props["row"], leading: React.ReactNode) {
  if (typeof row === "function") return row(leading);
  if (!leading) return row;
  return <div className="flex items-center">{leading}<div className="min-w-0 flex-1">{row}</div></div>;
}

export function SidebarConversationRow({ node, reserveSlot, isHiddenFiledSession, ...p }: Omit<Props, "directionTree" | "features" | "dragHeaderProps"> & { node?: Direction; reserveSlot: boolean }) {
  if (!hasVisibleDirectionChildren(node, isHiddenFiledSession)) return <>{drawRow(p.row, reserveSlot ? CONVERSATION_SPACER : null)}</>;
  return <DirectionTasks key={p.id} node={node} mode="conversation" isHiddenFiledSession={isHiddenFiledSession} {...p} />;
}

export type SidebarDirectionsSectionProps = {
  directions: readonly SidebarDirectionEntry[];
  label?: string;
  nameOf: (entry: SidebarDirectionEntry) => string;
  renderRow: (entry: SidebarDirectionEntry) => React.ReactNode | ((leading: React.ReactNode) => React.ReactNode);
  reg: RegFn;
  hover: (k: string | null) => void;
  go: GoFn;
  onNavigate?: () => void;
  /** Optional controlled direction tree for reusable shell hosts. */
  directionTree?: DirectionTree | null;
  /** Optional controlled agent sessions for reusable shell hosts. */
  agentSessions?: readonly Session[];
  /** Optional controlled feature list for reusable shell hosts. */
  features?: readonly string[];
  /** Called with the new visible direction id order after a drag-and-drop reorder (#25389). */
  onReorder?: (order: string[]) => void;
  /** Filters out filed sessions already displayed in the top-level Pinned section of this sidebar container. */
  isHiddenFiledSession?: (filed: Pick<DirectionFiledSession, "machine_id" | "session_id" | "assistant">) => boolean;
  /** Currently active or located direction id, kept reachable across section/overflow folds. */
  activeId?: string;
  /** Per-direction attention/running counts for compact folded summaries; falls back to `directionTree` counts when omitted. */
  counts?: ReadonlyMap<string, LeaderCounts>;
  /** Optional controlled maximum visible directions before overflow folding (`0` = unlimited). Reads browser preference when omitted. */
  maxVisible?: number;
  /** Browser-local fold key for whole-section collapse (defaults to `"directions"`). */
  foldKey?: string;
  /** Section container marker (`"directions"` default; `"pinned"` sets `data-pinned-conversations` for unified Pinned). */
  dataAttr?: "directions" | "pinned";
  /** Optional custom item renderer (used by orthogonal Pinned to mix direction rows and ordinary pinned chats with shared drag-and-drop). */
  renderItem?: (entry: SidebarDirectionEntry, dragHeaderProps?: DirectionDragHeaderProps) => React.ReactNode;
};

/** Controlled pinned-directions section reusable across default sidebar and web_shells hosts. */
export function SidebarDirectionsSection({
  directions,
  label = t("sidebar.directions"),
  nameOf,
  renderRow,
  reg,
  hover,
  go,
  onNavigate,
  directionTree,
  agentSessions,
  features,
  onReorder,
  isHiddenFiledSession,
  activeId,
  counts,
  maxVisible,
  foldKey = DIRECTIONS_FOLD_KEY,
  dataAttr = "directions",
  renderItem,
}: SidebarDirectionsSectionProps) {
  const storedMaxVisible = useDirectionsMaxVisible();
  const effectiveMaxVisible = maxVisible ?? storedMaxVisible;
  const holdsActive = Boolean(activeId && directions.some((d) => d.id === activeId));
  const [sectionFolded, toggleSection] = useFolded(foldKey, false, {
    holds: holdsActive ? activeId : false,
  });
  const [overflowOpen, setOverflowOpen] = useState(false);
  if (overflowOpen && (effectiveMaxVisible <= 0 || directions.length <= effectiveMaxVisible)) {
    setOverflowOpen(false);
  }
  const { visible, hidden, hasOverflow } = useMemo(
    () => partitionVisibleDirections(directions, effectiveMaxVisible, overflowOpen, activeId),
    [directions, effectiveMaxVisible, overflowOpen, activeId],
  );
  const effectiveCounts = useMemo(() => {
    if (counts) return counts;
    const map = new Map<string, LeaderCounts>();
    for (const node of directionTree?.directions ?? []) {
      if (node.id && !node.secretary) map.set(node.id, directionCounts(node));
    }
    return map;
  }, [counts, directionTree]);
  const sectionCounts = useMemo(
    () => (sectionFolded ? directionFoldedCounts(directions, effectiveCounts, unreadShown) : null),
    [sectionFolded, directions, effectiveCounts],
  );
  const overflowCounts = useMemo(
    () => (!sectionFolded && hasOverflow && !overflowOpen ? directionFoldedCounts(hidden, effectiveCounts, unreadShown) : null),
    [sectionFolded, hasOverflow, overflowOpen, hidden, effectiveCounts],
  );
  const canReorder = Boolean(onReorder && !sectionFolded && visible.length > 1);
  const [drop, setDrop] = useState<DirectionDrop | null>(null);
  const dropRef = useRef<DirectionDrop | null>(null);
  const updateDrop = (next: DirectionDrop | null) => {
    dropRef.current = next;
    setDrop(next);
  };
  useEffect(() => {
    if (!canReorder && dropRef.current) {
      dropRef.current = null;
      setDrop(null);
    }
  }, [canReorder]);
  if (directions.length === 0) return null;
  const activeDrop = canReorder ? drop : null;
  const sectionTally = sectionCounts && hasFoldedCounts(sectionCounts)
    ? <StateTally chats counts={sectionCounts} />
    : undefined;
  return (
    <div {...(dataAttr === "pinned" ? { "data-pinned-conversations": "" } : { "data-directions-section": "" })}>
      <SubHeading label={label} folded={sectionFolded} onToggle={toggleSection} tally={sectionTally} />
      <Collapse open={!sectionFolded} sidebarFold>
        <div
          className="sidebar-indent"
          data-conv-rows=""
          inert={sectionFolded || undefined}
          onDragLeave={canReorder ? (e) => {
            if (!e.currentTarget.contains(e.relatedTarget as Node | null) && dropRef.current) {
              updateDrop({ ...dropRef.current, over: null });
            }
          } : undefined}
          onMouseOver={canReorder ? (e) => {
            if (dropRef.current) {
              e.stopPropagation();
              hover(null);
            }
          } : undefined}
        >
          {visible.map((d) => {
            const rowProps = {
              id: d.id,
              name: nameOf(d),
              row: renderItem ? null : renderRow(d),
              reg,
              hover,
              go,
              onNavigate,
              directionTree,
              agentSessions,
              features,
              isHiddenFiledSession,
            };
            if (!canReorder) return renderItem ? <div key={d.id}>{renderItem(d)}</div> : <SidebarDirectionRow key={d.id} {...rowProps} />;
            const dragging = activeDrop?.from === d.id;
            const line = activeDrop && activeDrop.over === d.id && activeDrop.from !== d.id
              ? (activeDrop.after ? "after" : "before")
              : undefined;
            const dragHeaderProps: DragHeaderProps = {
              draggable: true,
              onDragStart: (e) => {
                const target = e.target as HTMLElement | null;
                if (target?.closest("button")) {
                  e.preventDefault();
                  return;
                }
                e.stopPropagation();
                if (e.dataTransfer) {
                  e.dataTransfer.effectAllowed = "move";
                  e.dataTransfer.setData(DIRECTION_DRAG_MIME, d.id);
                  e.dataTransfer.setData("text/plain", d.id);
                }
                hover(null);
                updateDrop({ from: d.id, over: null, after: false });
              },
              onDragEnd: () => {
                updateDrop(null);
              },
            };
            return (
              <div
                key={d.id}
                data-direction-drag-item={d.id}
                data-direction-dragging={dragging ? "" : undefined}
                className={cx("relative", dragging && "opacity-50")}
                onDragOver={(e) => {
                  const current = dropRef.current;
                  if (!current) return;
                  e.preventDefault();
                  if (e.dataTransfer) e.dataTransfer.dropEffect = "move";
                  hover(null);
                  if (current.from === d.id) {
                    if (current.over !== null) updateDrop({ ...current, over: null });
                    return;
                  }
                  const box = e.currentTarget.getBoundingClientRect();
                  const after = e.clientY > box.top + box.height / 2;
                  if (current.over !== d.id || current.after !== after) {
                    updateDrop({ from: current.from, over: d.id, after });
                  }
                }}
                onDrop={(e) => {
                  const current = dropRef.current;
                  if (!current) return;
                  e.preventDefault();
                  e.stopPropagation();
                  const box = e.currentTarget.getBoundingClientRect();
                  const after = current.over === d.id ? current.after : e.clientY > box.top + box.height / 2;
                  updateDrop(null);
                  if (current.from === d.id) return;
                  const allIds = directions.map((item) => item.id);
                  const next = reorderDirectionIds(allIds, current.from, d.id, after);
                  if (next.some((id, idx) => id !== allIds[idx])) {
                    onReorder?.(next);
                  }
                }}
              >
                {line && (
                  <span
                    aria-hidden
                    data-direction-drop-line={line}
                    style={{ ...DIRECTION_DROP_LINE, [line === "after" ? "bottom" : "top"]: -1.5 }}
                  />
                )}
                {renderItem ? renderItem(d, dragHeaderProps) : <SidebarDirectionRow {...rowProps} dragHeaderProps={dragHeaderProps} />}
              </div>
            );
          })}
          {hasOverflow && (
            <button
              type="button"
              data-directions-overflow-toggle=""
              aria-expanded={overflowOpen}
              onClick={() => setOverflowOpen((open) => !open)}
              className="relative z-10 flex w-full sidebar-row items-center gap-1 rounded-row px-2 text-left text-label font-medium text-ink-3 transition-colors hover:bg-hover hover:text-ink-2 focus-visible:outline-2 focus-visible:outline-accent motion-reduce:transition-none [@media(pointer:coarse)]:min-h-11"
            >
              <span className="min-w-0 truncate">
                {overflowOpen ? t("sidebar.show_less") : t("sidebar.show_more", { count: hidden.length })}
              </span>
              <Icon
                name="chevronRight"
                size={11}
                stroke={2.2}
                className={cx("shrink-0 transition-transform motion-reduce:transition-none", overflowOpen && "rotate-180")}
              />
              {overflowCounts && hasFoldedCounts(overflowCounts) && (
                <StateTally chats counts={overflowCounts} className="ml-auto shrink-0" />
              )}
            </button>
          )}
        </div>
      </Collapse>
    </div>
  );
}

type DirectionTasksProps = Omit<Props, "directionTree" | "agentSessions"> & { node: Direction; mode?: "pinned" | "main" | "conversation" };

const DirectionTasks = memo(function DirectionTasks({ agentSessions, ...p }: DirectionTasksProps & { agentSessions?: readonly Session[] }) {
  if (agentSessions !== undefined) return <DirectionTasksView agentSessions={agentSessions} {...p} />;
  return <StoreDirectionTasks {...p} />;
});

function StoreDirectionTasks(p: DirectionTasksProps) {
  const agentSessions = useAgentSessions();
  return <DirectionTasksView agentSessions={agentSessions} {...p} />;
}

const DirectionTasksView = memo(function DirectionTasksView({ id, name, row, node, reg, hover, go, onNavigate, agentSessions, features, dragHeaderProps, reserveSlot, isHiddenFiledSession, mode = "pinned" }: DirectionTasksProps & { agentSessions: readonly Session[] }) {
  // only the saved fold (or folded): an open agent under it does not unfold it. Its rows are copies of the Agents list's,
  // which owns the open row (highlight, scroll to it): these register under their own keys and are never the open one
  const [folded, toggle] = useFolded(`direction:${id}`, true);
  const convPlacement = useSidebarConversationsPlacement();
  const panelId = useId();
  const unified = mode !== "pinned";
  const sessionsEnabled = useDirectionSessionsOn(features);
  const showDetailLink = !unified && sessionsEnabled;
  const visibleSessionCount = useMemo(() => {
    const list = node.sessions ?? [];
    if (!list.length) return 0;
    return isHiddenFiledSession ? list.filter((s) => !isHiddenFiledSession(s)).length : list.length;
  }, [node.sessions, isHiddenFiledSession]);
  const hasDisclosure = convPlacement.showDirectionTodos && Boolean(
    node.tasks?.length
    || (unified && visibleSessionCount > 0)
    || (showDetailLink && (visibleSessionCount > 0 || (Boolean(node.sessions?.length) && convPlacement.showDirectionDetails))),
  );
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || (e.key !== "ArrowRight" && e.key !== "ArrowLeft")) return;
    e.preventDefault();
    e.stopPropagation();
    if (folded === (e.key === "ArrowRight")) toggle();
  };
  // Compact 12px disclosure slot at L0 (8..20px, center 14px) with touch-hit extension on coarse pointers;
  // followed by 4px link padding so direction avatars align strictly at L_tree (24px) and titles at 52px.
  const chevron = cx("group/chevron touch-hit relative z-20 rounded-chip text-ink-3 transition-colors hover:bg-hover-2 hover:text-ink group-has-[[aria-current=page]]/row:hover:bg-hover", unified ? CONVERSATION_SLOT : "flex h-5 w-3 shrink-0 items-center justify-center [@media(pointer:coarse)]:w-7");
  const foldLabel = folded ? t("sidebar.direction_tasks_expand", { name }) : t("sidebar.direction_tasks_collapse", { name });
  const disclosure = !convPlacement.showDirectionTodos ? null : hasDisclosure ? (
    <button type="button" data-ui-placement={NAV_CONVERSATION_DIRECTION_TODOS} data-conversation-slot={unified ? "disclosure" : undefined} aria-expanded={!folded} aria-controls={unified && !folded ? panelId : undefined} aria-label={foldLabel} title={foldLabel} onClick={toggle} className={chevron}>
      <SidebarFoldChevron open={!folded} size={9} className="opacity-80 transition-transform group-hover/chevron:opacity-100" />
    </button>
  ) : reserveSlot !== false ? (
    // nothing to open: the name stays in the column of the others
    <span aria-hidden className={cx(chevron, "invisible")} />
  ) : null;
  const header = drawRow(row, disclosure);
  return (
    <div data-direction={id} className="sidebar-direction">
      {dragHeaderProps ? <div data-direction-drag-handle={id} {...dragHeaderProps}>{header}</div> : unified ? <div onKeyDown={onKeyDown}>{header}</div> : header}
      {hasDisclosure && (
        <Collapse open={!folded} sidebarFold>
          <div id={unified ? panelId : undefined} data-ui-placement={NAV_CONVERSATION_DIRECTION_TODOS} data-conversation-children={unified || undefined} data-direction-children={!unified || undefined} className={cx("flex flex-col gap-px", unified ? "sidebar-conversation-children" : "sidebar-direction-children")} inert={folded || undefined}>
            <Suspense fallback={null}>
              <SidebarDirectionContents node={node} mode={mode} agentSessions={agentSessions} showDetailLink={showDetailLink && !folded} showDirectionDetails={convPlacement.showDirectionDetails} isHiddenFiledSession={isHiddenFiledSession} reg={reg} hover={hover} go={go} onNavigate={onNavigate} />
            </Suspense>
          </div>
        </Collapse>
      )}
    </div>
  );
});
