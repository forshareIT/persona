// Content below a direction’s disclosure, loaded only when opened.
import { memo, useMemo } from "react";
import { t } from "../i18n";
import {
  filedSessionRoute,
  filedSessionStanding,
  filedSessionTitle,
  orderFiledSessions,
} from "../lib/direction-sessions";
import { directionAgentNodes, directionTaskNode } from "../lib/direction-agent-tree";
import type { Direction, DirectionFiledSession } from "../lib/direction-tree";
import { href, type Route } from "../lib/router";
import { stateName } from "../lib/state-labels";
import { useStore } from "../lib/store";
import type { Session } from "../lib/types";
import { cx } from "../ui/atoms";
import { useRpgRoleIcons } from "../ui/RpgRoleIcon";
import { StatusMark } from "../ui/StatusMark";
import type { GoFn, RegFn } from "./SidebarParts";
import { SidebarFooterLink } from "./shell/navigation/SidebarRows";
import { NAV_CONVERSATION_DIRECTION_DETAILS } from "./sidebar-placements";
import { ConversationAgentRow, TreeTodoRows } from "./SidebarTree";

interface SidebarDirectionFiledProps {
  directionId: string;
  hasTasks: boolean;
  showDirectionDetails?: boolean;
  sessions: readonly DirectionFiledSession[];
  agentSessions: readonly Session[];
  reg: RegFn;
  hover: (k: string | null) => void;
  go: GoFn;
}

const NO_CONVERSATIONS: readonly Session[] = [];

const SidebarDirectionFiled = memo(function SidebarDirectionFiled({
  directionId,
  hasTasks,
  showDirectionDetails = true,
  sessions,
  agentSessions,
  reg,
  hover,
  go,
}: SidebarDirectionFiledProps) {
  const conversations = useStore((s) => s.assistant?.conversations ?? NO_CONVERSATIONS);
  const rpgIcons = useRpgRoleIcons();
  const liveByKey = useMemo(
    () => new Map(agentSessions.map((s) => [`${s.machine_id}/${s.session_id}`, s])),
    [agentSessions],
  );
  const ordered = useMemo(() => orderFiledSessions(sessions), [sessions]);
  const detailRoute: Route = { name: "todos", direction: directionId };
  const viewAllKey = `d:${directionId}:all`;

  return (
    <>
      {ordered.length > 0 && (
        <div data-direction-filed-list={directionId} className={cx("flex flex-col gap-px", hasTasks && "mt-1 border-t border-line/70 pt-1")}>
          {ordered.map((s) => {
            const key = `${s.machine_id}/${s.session_id}`;
            const rowK = `d:${directionId}:f:${key}`;
            const live = liveByKey.get(key) ?? conversations.find((c) => c.session_id === s.session_id);
            const route = filedSessionRoute(s, live, conversations);
            const title = filedSessionTitle(s, live, t("direction-sessions.agent_fallback"));
            const standing = filedSessionStanding(s, live?.state);
            const word = standing.kind === "state" ? stateName(standing.state) : "";
            const tone = standing.kind === "state"
              ? standing.state === "needs_you"
                ? "text-status-needs-ink"
                : standing.state === "working"
                  ? "text-orange"
                  : "text-ink-3"
              : "text-ink-3";
            return (
              <a
                key={key}
                ref={reg(rowK)}
                href={href(route)}
                onClick={go(route)}
                onMouseEnter={() => hover(rowK)}
                data-direction-filed={key}
                aria-label={word ? `${title}, ${word}` : title}
                className="relative z-10 flex min-h-[var(--sidebar-row)] items-center gap-2 rounded-control py-1 pl-6 sidebar-direction-end text-tree-row text-ink transition-colors focus-visible:outline-2 focus-visible:outline-accent"
              >
                <span className="relative inline-flex size-5 shrink-0 items-center justify-center">
                  {rpgIcons ? (
                    <>
                      <rpgIcons.RpgRoleIcon role={rpgIcons.sessionRpgRole(live)} size={20} />
                      {standing.dot !== "idle" && (
                        <span className="absolute -bottom-0.5 -right-0.5 flex rounded-full bg-canvas p-px">
                          <StatusMark state={standing.dot} size="sm" label={false} />
                        </span>
                      )}
                    </>
                  ) : (
                    <StatusMark state={standing.dot} size="sm" label={false} />
                  )}
                </span>
                <span className="min-w-0 flex-1 truncate">{title}</span>
                {word && (
                  <span className={cx("shrink-0 text-submeta font-medium whitespace-nowrap", tone)}>
                    {word}
                  </span>
                )}
              </a>
            );
          })}
        </div>
      )}
      {showDirectionDetails && (
        <SidebarFooterLink
          ref={reg(viewAllKey)}
          href={href(detailRoute)}
          onClick={go(detailRoute)}
          onMouseEnter={() => hover(viewAllKey)}
          data-direction-view-all={directionId}
          data-ui-placement={NAV_CONVERSATION_DIRECTION_DETAILS}
          align="branch"
          label={t("external-sources.direction_details")}
        />
      )}
    </>
  );
});

export default function SidebarDirectionContents({ node, mode, agentSessions, showDetailLink, showDirectionDetails = true, isHiddenFiledSession, reg, hover, go, onNavigate }: Pick<SidebarDirectionFiledProps, "agentSessions" | "reg" | "hover" | "go"> & { node: Direction; mode: "pinned" | "main" | "conversation"; showDetailLink: boolean; showDirectionDetails?: boolean; isHiddenFiledSession?: (filed: Pick<DirectionFiledSession, "machine_id" | "session_id" | "assistant">) => boolean; onNavigate?: () => void }) {
  const visibleSessions = useMemo(() => {
    const list = node.sessions ?? [];
    return isHiddenFiledSession ? list.filter((s) => !isHiddenFiledSession(s)) : list;
  }, [node.sessions, isHiddenFiledSession]);
  const { todos, direct } = useMemo(() => {
    const sessions = new Map(agentSessions.map((s) => [`${s.machine_id}/${s.session_id}`, s]));
    const placed = new Set<string>();
    const todos = (node.tasks ?? []).map((td) => directionTaskNode(td, sessions, placed, { keyPrefix: "direction:task:", folded: true, standIns: true }));
    const direct = mode === "pinned" ? [] : directionAgentNodes(orderFiledSessions(visibleSessions), sessions, placed, true);
    return { todos, direct };
  }, [agentSessions, mode, node.tasks, visibleSessions]);
  const row = { keyPrefix: `d:${node.id}:`, reg, hover, go };
  return <>
    {todos.map((td) => mode === "conversation" && td.sessions.length === 1 && td.todoId ? (
      <ConversationAgentRow key={td.key} session={td.sessions[0]} todo={{ id: td.todoId, title: td.name }} needsYou={td.taskState === "needs_you"} {...row} />
    ) : (
      <TreeTodoRows key={td.key} td={td} alignDirectionEnd={mode === "pinned"} activeKey="" onNavigate={onNavigate} {...row} />
    ))}
    {direct.map(({ key, session }) => <ConversationAgentRow key={key} session={session} {...row} />)}
    {showDetailLink && <SidebarDirectionFiled directionId={node.id} hasTasks={todos.length > 0} showDirectionDetails={showDirectionDetails} sessions={visibleSessions} agentSessions={agentSessions} reg={reg} hover={hover} go={go} />}
  </>;
}
