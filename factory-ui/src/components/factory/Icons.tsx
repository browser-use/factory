import type { ReactNode } from "react";
import type { IssueState, Severity } from "@/lib/factory";

// Linear-style glyphs for issues, drawn here: 14px, 1.5 stroke, colours fixed so they read the same in both themes.
const GREY = "#95a2b3";

const line = {
  fill: "none",
  strokeWidth: 1.5,
  strokeLinecap: "round",
  strokeLinejoin: "round",
} as const;

export const Svg = ({
  size = 14,
  children,
}: {
  size?: number;
  children: ReactNode;
}) => (
  <svg width={size} height={size} viewBox="0 0 14 14" aria-hidden="true">
    {children}
  </svg>
);

/** A filled disc with a white tick, or a white cross. */
const Disc = ({ c, cross }: { c: string; cross?: boolean }) => (
  <>
    <circle cx="7" cy="7" r="7" fill={c} />
    <path
      d={cross ? "M5 5l4 4M9 5l-4 4" : "M4.2 7.2 6.1 9.1 9.8 5.2"}
      stroke="#fff"
      {...line}
    />
  </>
);

export function StatusIcon({ s, size = 14 }: { s: IssueState; size?: number }) {
  const ring = (c: string, dash?: string) => (
    <circle
      cx="7"
      cy="7"
      r="6"
      fill="none"
      stroke={c}
      strokeWidth="1.5"
      strokeDasharray={dash}
    />
  );
  const body = {
    backlog: ring(GREY, "1.4 1.75"),
    todo: ring(GREY),
    in_progress: (
      <>
        {ring("#F2C94C")}
        <path d="M7 7V3.5A3.5 3.5 0 0 0 7 10.5Z" fill="#F2C94C" />
      </>
    ),
    in_review: (
      <>
        {ring("#4CB782")}
        <path d="M7 7V3.5A3.5 3.5 0 1 1 3.5 7Z" fill="#4CB782" />
      </>
    ),
    done: <Disc c="#5E6AD2" />,
    canceled: <Disc c={GREY} cross />,
    duplicate: <Disc c={GREY} cross />,
  }[s];
  return <Svg size={size}>{body}</Svg>;
}

// Linear's priority names for our severities; the stored values stay critical..info
export const PRIORITY_NAME: Record<Severity, string> = {
  critical: "Urgent",
  high: "High",
  medium: "Medium",
  low: "Low",
  info: "No priority",
};

export function PriorityIcon({ p, size = 14 }: { p: Severity; size?: number }) {
  let body: ReactNode;
  if (p === "critical")
    body = (
      <>
        <rect x="1" y="1" width="12" height="12" rx="3" fill="#F2994A" />
        <rect x="6.25" y="3.5" width="1.5" height="4.6" rx=".75" fill="#fff" />
        <circle cx="7" cy="10.2" r=".9" fill="#fff" />
      </>
    );
  else if (p === "info")
    body = [1.5, 5.5, 9.5].map((x) => (
      <rect
        key={x}
        x={x}
        y="6.25"
        width="3"
        height="1.5"
        rx=".75"
        fill={GREY}
      />
    ));
  else {
    const lit = { high: 3, medium: 2, low: 1 }[p];
    body = [
      [1.5, 8],
      [5.5, 5],
      [9.5, 2],
    ].map(([x, y], n) => (
      <rect
        key={x}
        x={x}
        y={y}
        width="3"
        height={12.5 - y}
        rx="1"
        fill={n < lit ? "var(--ink2)" : "var(--ink3)"}
        opacity={n < lit ? 1 : 0.45}
      />
    ));
  }
  return <Svg size={size}>{body}</Svg>;
}
