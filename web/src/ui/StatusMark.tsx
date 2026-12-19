import type { CSSProperties } from "react";
import { stateColor } from "../lib/format";
import { FOLDED_ORDER, type FoldedCounts } from "../lib/folded-counts";
import { t } from "../i18n";
import { BUSY_MOTION } from "../lib/busy-motion";
import { Icon } from "./icons";
import type { StatusMarkState } from "../lib/types";
import { STATE_LABEL, stateCount, stateName } from "../lib/state-labels";

/** How a state is drawn (#3559, after Moshi). The shapes differ, so a state never rests on color alone:
 *  - arc: working, a short arc that turns;
 *  - alert: needs you, a glowing dot with a thin ring around it;
 *  - glow: done and not seen, a glowing dot;
 *  - dot: idle or unknown, a plain dot; seen and awaiting the user's reply (Awaiting Reply, #5096), or done before
 *    anybody looked (Just finished, #9751), a plain dot in the unread tint, between the glowing unread dot and the grey
 *    seen one;
 *  - ring: offline, a hollow ring;
 *  - wait: working, but only waiting on background commands (#6045): a clock in the faded working color, the same clock
 *    as the chat's running bar says it with. */
export type MarkShape = "arc" | "alert" | "glow" | "dot" | "ring" | "wait";

const SHAPE: Record<StatusMarkState, MarkShape> = { done: "glow", error: "alert", working: "arc", needs_you: "alert", unread: "glow", idle: "dot", unknown: "dot", offline: "ring" };

/** The shape and the color token a state is drawn with. */
export function markOf(state: StatusMarkState): { shape: MarkShape; color: string } {
  return { shape: SHAPE[state], color: stateColor(state) };
}

/** The one place an agent's state is drawn: sidebar rows, the session header, the terminal tree, the palette, pane
 *  tabs, subagent cards. Sizes, glow and the arc's speed are tokens (styles.css, "status marks"); `sm` is for the
 *  dense rows. Reduced motion slows the arc (the busy-motion class, lib/busy-motion.ts), it does not stop it. */
export function StatusMark({ state, size = "md", label = true, awaiting = false, finished = false, waiting = false }: { state: StatusMarkState; size?: "sm" | "md"; label?: boolean; /** Seen and awaiting the user's reply (lib/agent-groups.ts awaitsReply); only drawn on an idle state. */ awaiting?: boolean; /** Just finished (lib/agent-groups.ts justFinished); only drawn on an idle state. */ finished?: boolean; /** Working only because background commands wait (lib/format.ts backgroundWaiting); only drawn on a working state. */ waiting?: boolean }) {
  const reply = awaiting && state === "idle";
  const done = finished && state === "idle" && !reply;
  const bg = waiting && state === "working";
  const { shape, color } = reply || done ? { shape: "dot" as const, color: stateColor("unread") } : bg ? { shape: "wait" as const, color: "var(--status-waiting)" } : markOf(state);
  const style = { "--mark-color": color } as CSSProperties;
  const name = reply ? stateName("awaits_reply") : done ? stateName("just_finished") : bg ? stateName("bg_waiting") : STATE_LABEL[state];
  const a11y = label ? ({ role: "img", "aria-label": name } as const) : ({ "aria-hidden": true } as const);
  if (shape === "wait") {
    return (
      <span {...a11y} className="status-mark" data-shape={shape} data-state="bg_waiting" data-size={size} style={style}>
        <Icon name="clock" stroke={2.2} />
      </span>
    );
  }
  if (shape === "arc") {
    // Moshi's loader: a circle drawn as 28 of 100 units, round caps, turning once in 0.9 s.
    return (
      <svg {...a11y} className={`status-mark ${BUSY_MOTION}`} data-shape={shape} data-state={state} data-size={size} style={style} viewBox="0 0 18 18">
        <circle cx="9" cy="9" r="7.5" fill="none" stroke="currentColor" strokeWidth="3" strokeLinecap="round" pathLength={100} strokeDasharray="28 72" />
      </svg>
    );
  }
  return <span {...a11y} className="status-mark" data-shape={shape} data-state={reply ? "awaits_reply" : done ? "just_finished" : state} data-size={size} style={style} />;
}

/** The working arc that orbits a circular Persona avatar (`circle`) or a concentric rounded-square RPG tile (`tile`). */
export function PersonaProgressOrbit({ shape = "circle", size }: { shape?: "circle" | "tile"; size?: 22 | 24 }) {
  if (shape === "tile") {
    const box = size ?? 24;
    const span = box - 1.5;
    // Concentric radius = inner tile radius (25% of inner icon) + 1.25px stroke-center offset: 5 + 1.25 = 6.25 (24px), 4.5 + 1.25 = 5.75 (22px).
    const rx = box === 22 ? 5.75 : 6.25;
    return (
      <svg
        aria-hidden
        data-persona-orbit
        data-orbit-shape="tile"
        className="status-mark sidebar-persona-orbit"
        data-shape="arc"
        data-state="working"
        style={{ "--sidebar-tile-orbit": `${box}px` } as CSSProperties}
        viewBox={`0 0 ${box} ${box}`}
      >
        <rect
          x="0.75"
          y="0.75"
          width={span}
          height={span}
          rx={rx}
          ry={rx}
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeLinecap="round"
          pathLength={100}
          strokeDasharray="28 72"
          className={`sidebar-tile-orbit-track ${BUSY_MOTION}`}
        />
      </svg>
    );
  }
  return (
    <svg aria-hidden data-persona-orbit className={`status-mark sidebar-persona-orbit ${BUSY_MOTION}`} data-shape="arc" data-state="working" viewBox="0 0 22 22">
      <circle cx="11" cy="11" r="10.25" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" pathLength={100} strokeDasharray="28 72" />
    </svg>
  );
}

/** What a folded group still shows of its agents: a mark and a monospace count for each of needs you, working and done,
 *  needs you first. Spoken as one phrase; the marks and numbers themselves are hidden from a screen reader. `chats`:
 *  the group holds Persona chats, not agents (the sidebar's Persona chats and Recent, #13425), and the phrase says so. */
export function StateTally({ counts, className, chats = false, rest = 0 }: { counts: FoldedCounts; className?: string; chats?: boolean; /** The others (idle, offline), a grey mark and number after the states, as the phone's group headings end. */ rest?: number }) {
  const shown = FOLDED_ORDER.filter((k) => counts[k.key] > 0);
  if (!shown.length) return null;
  const list = shown.map((k) => stateCount(k.key, counts[k.key])).join(t("sidebar.list_separator"));
  const label = chats ? t("sidebar.folded_chats", { list }) : t("sidebar.folded_states", { list });
  return (
    <span title={label} className={className ? `state-tally ${className}` : "state-tally"} data-testid="state-tally">
      <span className="sr-only">{label}</span>
      {shown.map((k) => (
        <span key={k.key} aria-hidden data-state={"waiting" in k && k.waiting ? "bg_waiting" : k.state}>
          <StatusMark state={k.state} size="sm" label={false} waiting={"waiting" in k && k.waiting} />
          {counts[k.key]}
        </span>
      ))}
      {rest > 0 && (
        <span aria-hidden data-state="idle">
          <StatusMark state="idle" size="sm" label={false} />
          {rest}
        </span>
      )}
    </span>
  );
}
