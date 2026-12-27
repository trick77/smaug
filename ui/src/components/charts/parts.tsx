// What the charts share on screen: frame, tooltip, axes, names at the right
// end.
import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type PointerEvent,
  type ReactNode,
} from "react";

import { px, spread, type TimeTick } from "./scale";

// A series' colour: bad and warn are levels, ref is the dashed reference line.
export type Tone = "ink" | "muted" | "bad" | "warn" | "sand" | "ref";

export const LineKey = ({ tone }: { tone: Tone }) => (
  <i className={`lk lk-${tone}`} />
);

export function Hatch({ id }: { id: string }) {
  return (
    <pattern
      id={id}
      width="4"
      height="4"
      patternUnits="userSpaceOnUse"
      patternTransform="rotate(45)"
    >
      <rect className="hatch" width="1.5" height="4" />
    </pattern>
  );
}

// Frame is a chart's drawing with what lies above it. onPoint gets the
// pointer's place in it, nothing once it left. A finger always leaves when it
// lifts: its place holds until a tap elsewhere or a scroll.
export function Frame({
  boxRef,
  width,
  height,
  label,
  onPoint,
  above,
  children,
}: {
  boxRef: (el: HTMLElement | null) => void;
  width: number;
  height: number;
  // What the chart shows, with its headline numbers.
  label: string;
  onPoint: (point?: { x: number; y: number }) => void;
  above?: ReactNode;
  children: ReactNode;
}) {
  // This frame's element while a finger's place holds.
  const [touched, setTouched] = useState<Element>();
  const move = (e: PointerEvent) => {
    const { left, top } = e.currentTarget.getBoundingClientRect();
    setTouched(e.pointerType === "touch" ? e.currentTarget : undefined);
    onPoint({ x: e.clientX - left, y: e.clientY - top });
  };
  useEffect(() => {
    if (!touched) return;
    const leave = () => {
      setTouched(undefined);
      onPoint();
    };
    const down = (e: Event) => {
      if (!touched.contains(e.target as Node)) leave();
    };
    document.addEventListener("pointerdown", down);
    // Captured: a scroll does not bubble.
    document.addEventListener("scroll", leave, true);
    return () => {
      document.removeEventListener("pointerdown", down);
      document.removeEventListener("scroll", leave, true);
    };
  }, [touched, onPoint]);
  return (
    <div
      ref={boxRef}
      className="chart"
      onPointerDown={move}
      onPointerMove={move}
      onPointerLeave={(e) => {
        if (e.pointerType !== "touch") onPoint();
      }}
    >
      <svg
        role="img"
        aria-label={label}
        width={width}
        height={height}
        viewBox={`0 0 ${width} ${height}`}
      >
        {children}
      </svg>
      {above}
    </div>
  );
}

// Tip stands beside the span from to to, on the side with room.
export function Tip({
  title,
  from,
  to,
  top = -6,
  children,
}: {
  title: string;
  from: number;
  to: number;
  top?: number;
  children: ReactNode;
}) {
  const ref = useRef<HTMLDivElement>(null);
  // Before the paint: its own width decides the side.
  useLayoutEffect(() => {
    const tip = ref.current!;
    const room = tip.parentElement!.clientWidth;
    const width = tip.offsetWidth;
    let left = to + 8;
    if (left + width > room) left = from - 8 - width;
    if (left < 0) left = Math.max(0, Math.min(room - width, to + 8));
    tip.style.left = `${left}px`;
  });
  return (
    <div ref={ref} className="tip chart-tip" style={{ top }} aria-hidden="true">
      <div className="tip-head">{title}</div>
      {children}
    </div>
  );
}

export function TipRow({
  mark,
  label,
  value,
  zero = false,
}: {
  mark?: ReactNode;
  label: string;
  value: string;
  zero?: boolean;
}) {
  return (
    <div className={zero ? "tip-row zero" : "tip-row"}>
      <span>
        {mark}
        {label}
      </span>
      <b>{value}</b>
    </div>
  );
}

export function YAxis({
  ticks,
  yOf,
  left,
  right,
  text,
}: {
  ticks: number[];
  yOf: (value: number) => number;
  left: number;
  right: number;
  text: (value: number) => string;
}) {
  return ticks.map((t, i) => {
    const y = Math.round(yOf(t)) + 0.5;
    return (
      <g key={t}>
        {i > 0 && (
          <line className="c-grid" x1={left} x2={right} y1={y} y2={y} />
        )}
        <text className="c-tick" x={left - 8} y={y + 3.5} textAnchor="end">
          {text(t)}
        </text>
      </g>
    );
  });
}

export function XAxis({
  ticks,
  left,
  plot,
  base,
  width,
}: {
  ticks: TimeTick[];
  left: number;
  // The plot's width, and the whole drawing's.
  plot: number;
  base: number;
  width: number;
}) {
  const y = Math.round(base) + 0.5;
  return (
    <>
      <line className="c-base" x1={left} x2={left + plot} y1={y} y2={y} />
      {ticks.map(({ at, label }) => {
        const x = Math.round(left + at * plot) + 0.5;
        // No room for its label before the right edge.
        if (x + 5 + label.length * 6.8 > width) return null;
        return (
          <g key={at}>
            <line className="c-base" x1={x} x2={x} y1={y} y2={y + 17} />
            <text className="c-xtick" x={x + 5} y={y + 14}>
              {label}
            </text>
          </g>
        );
      })}
    </>
  );
}

export type End = { y: number; tone: Tone; text: string };

// endsWidth is the room Ends needs beside the plot.
export const endsWidth = (texts: string[]) =>
  30 + Math.max(...texts.map((t) => t.length)) * 6.6;

// Ends names lines at the plot's right edge, kept apart.
export function Ends({
  ends,
  x,
  top,
  base,
}: {
  ends: End[];
  x: number;
  top: number;
  base: number;
}) {
  const ys = spread(
    ends.map((e) => e.y),
    16,
    top + 4,
    base - 3,
  );
  return ends.map((e, i) => {
    const y = px(ys[i]);
    return (
      <g key={e.text}>
        <line
          className={e.tone === "ref" ? "c-ref" : `c-ln s-${e.tone}`}
          x1={x + 10}
          x2={x + 22}
          y1={y}
          y2={y}
        />
        <text className="c-label" x={x + 27} y={y + 4}>
          {e.text}
        </text>
      </g>
    );
  });
}

// EndsLegend names the lines above a chart too narrow for Ends.
export function EndsLegend({ ends }: { ends: Omit<End, "y">[] }) {
  return (
    <span className="legend">
      {ends.map((e) => (
        <span key={e.text}>
          <LineKey tone={e.tone} />
          {e.text}
        </span>
      ))}
    </span>
  );
}
