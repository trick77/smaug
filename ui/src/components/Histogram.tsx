// Histogram: lines over time, one bar per step, stacked by level.
import { useEffect, useId, useRef, useState } from "react";

import type { HistogramBucket } from "../api/client";
import { sep } from "../router";

export const pad = (n: number, width = 2) => String(n).padStart(width, "0");
const months = "Jan Feb Mar Apr May Jun Jul Aug Sep Oct Nov Dec".split(" ");

// Local times. The browser's Date keeps milliseconds of the line's time.
export const dayOf = (d: Date) => `${d.getDate()} ${months[d.getMonth()]}`;
export const dateOf = (d: Date) => `${dayOf(d)} ${d.getFullYear()}`;
export const clockOf = (d: Date) => `${minuteOf(d)}:${pad(d.getSeconds())}`;
const minuteOf = (d: Date) => `${pad(d.getHours())}:${pad(d.getMinutes())}`;

// rangeText is a time range as short as it stays clear: the seconds, the
// second day and the year only where they say something. A range counted back
// from now starts at any second, which matters to a short one only.
export function rangeText(from: Date, to: Date, between = " – "): string {
  const short = to.getTime() - from.getTime() < 10 * 60_000;
  const thisYear = new Date().getFullYear();
  const day = (d: Date) => (d.getFullYear() === thisYear ? dayOf : dateOf)(d);
  const clock =
    short && (from.getSeconds() || to.getSeconds()) ? clockOf : minuteOf;
  const toDay = dateOf(from) === dateOf(to) ? "" : `${day(to)} `;
  return `${day(from)} ${clock(from)}${between}${toDay}${clock(to)}`;
}

// From the bottom of a bar to its top.
const levels = [
  { key: "error", label: "error" },
  { key: "warn", label: "warn" },
  { key: "info", label: "info" },
  { key: "debug", label: "debug" },
  { key: "none", label: "no level" },
] as const;

const fmt = (n: number) => n.toLocaleString("en-US");
const linesText = (n: number) => `${fmt(n)} ${n === 1 ? "line" : "lines"}`;
const totalOf = (b: HistogramBucket) =>
  levels.reduce((sum, { key }) => sum + b[key], 0);

const units = [
  { seconds: 86_400, name: "d" },
  { seconds: 3600, name: "h" },
  { seconds: 60, name: "min" },
];

// stepText names a step in the largest unit that divides it.
function stepText(seconds: number): string {
  const unit = units.find((u) => seconds % u.seconds === 0);
  return unit ? `${seconds / unit.seconds} ${unit.name}` : `${seconds} s`;
}

// gridOf is one or two round line counts to draw a gridline at, the upper one
// close below the highest bar.
function gridOf(peak: number): number[] {
  if (peak < 2) return [1];
  const ten = 10 ** Math.floor(Math.log10(peak / 2));
  const step = [8, 6, 5, 4, 3, 2.5, 2, 1.5, 1]
    .map((f) => f * ten)
    .find((s) => Number.isInteger(s) && 2 * s <= peak)!;
  return [step, 2 * step];
}

const day = 86_400;
const tickSteps = [
  ...[1, 2, 5, 10, 15, 30],
  ...[1, 2, 5, 10, 15, 30].map((m) => m * 60),
  ...[1, 2, 3, 4, 6, 12].map((h) => h * 3600),
  ...[1, 2, 4, 7].map((d) => d * day),
];

// ticksOf is a handful of round local times from start to end, with the day
// where it changes.
function ticksOf(start: number, end: number) {
  const span = (end - start) / 1000;
  const step =
    tickSteps.find((s) => span / s <= 6) ?? Math.ceil(span / day / 6) * day;
  const first = new Date(start);
  const ticks: { at: number; label: string }[] = [];
  let before: Date | undefined;
  // Counted on the wall clock from midnight, so that a change to or from
  // summer time does not shift the later ones.
  const tick = (i: number) =>
    new Date(
      first.getFullYear(),
      first.getMonth(),
      first.getDate(),
      0,
      0,
      i * step,
    );
  const passed =
    first.getHours() * 3600 + first.getMinutes() * 60 + first.getSeconds();
  for (let i = Math.floor(passed / step); tick(i).getTime() < end; i++) {
    const time = tick(i);
    if (time < first || (before && time <= before)) continue;
    const dated = !before || dateOf(before) !== dateOf(time);
    const clock = (step < 60 ? clockOf : minuteOf)(time);
    const label =
      step >= day ? dayOf(time) : dated ? `${dayOf(time)} ${clock}` : clock;
    before = time;
    const at = (time.getTime() - start) / (end - start);
    // No room for its label before the right edge.
    if (at <= (dated ? 0.88 : 0.94)) ticks.push({ at, label });
  }
  return ticks;
}

const percent = (part: number) => `${part * 100}%`;

// indexAt is the bar at a pointer's x, the outermost one beyond the edges.
function indexAt(plot: Element, clientX: number, count: number): number {
  const { left, width } = plot.getBoundingClientRect();
  const at = Math.floor(((clientX - left) / width) * count);
  return Math.min(count - 1, Math.max(0, at));
}

// Drag is a selection being made; other buckets than its own end it.
type Drag = { buckets: HistogramBucket[]; from: number; to: number };

export function Histogram({
  buckets,
  stepSeconds,
  height = 128,
  onSelect,
}: {
  // Every step of the range, oldest first.
  buckets: HistogramBucket[];
  stepSeconds: number;
  // The bars' height in pixels.
  height?: number;
  // Asked for the time of the bars dragged across, or of the one clicked.
  onSelect?: (start: string, end: string) => void;
}) {
  const plot = useRef<HTMLDivElement>(null);
  const hatch = useId();
  // The bar under the pointer or with the focus.
  const [active, setActive] = useState<number>();
  // The bar Tab leads to, the arrow keys move on from there.
  const [stop, setStop] = useState(0);
  const [dragged, setDrag] = useState<Drag>();
  const drag = dragged?.buckets === buckets ? dragged : undefined;

  const count = buckets.length;
  const startOf = (i: number) => new Date(buckets[i].time);
  const endOf = (i: number) =>
    new Date(Date.parse(buckets[i].time) + stepSeconds * 1000);
  const select = (from: number, to: number) =>
    onSelect?.(
      startOf(Math.min(from, to)).toISOString(),
      endOf(Math.max(from, to)).toISOString(),
    );

  // On the window: a drag may leave the chart and end outside of it.
  useEffect(() => {
    if (!drag) return;
    const move = (e: PointerEvent) =>
      setDrag({ ...drag, to: indexAt(plot.current!, e.clientX, count) });
    const up = (e: PointerEvent) => {
      setDrag(undefined);
      select(drag.from, indexAt(plot.current!, e.clientX, count));
    };
    const cancel = () => setDrag(undefined);
    const key = (e: KeyboardEvent) => {
      if (e.key === "Escape") cancel();
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
    window.addEventListener("pointercancel", cancel);
    window.addEventListener("keydown", key);
    return () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      window.removeEventListener("pointercancel", cancel);
      window.removeEventListener("keydown", key);
    };
  });

  const totals = levels.map(({ key, label }) => ({
    key,
    label,
    total: buckets.reduce((sum, b) => sum + b[key], 0),
  }));
  const total = totals.reduce((sum, t) => sum + t.total, 0);
  const head = (
    <div className="hist-head">
      <span>
        <b>{linesText(total)}</b>
        {sep}
        {stepText(stepSeconds)} per bar
      </span>
      <span className="legend">
        {totals
          .filter((t) => t.total > 0)
          .map((t) => (
            <span key={t.key}>
              <i className={`sw sw-${t.key}`} />
              {t.label} <b>{fmt(t.total)}</b>
            </span>
          ))}
      </span>
    </div>
  );
  const ticks =
    count > 0 ? ticksOf(startOf(0).getTime(), endOf(count - 1).getTime()) : [];
  const axis = (
    <div className="axis" aria-hidden="true">
      {ticks.map((t) => (
        <span key={t.at} style={{ left: percent(t.at) }}>
          {t.label}
        </span>
      ))}
    </div>
  );
  if (total === 0)
    return (
      <div>
        {head}
        <div className="plot plot-empty" style={{ height }}>
          No lines in this range
        </div>
        {axis}
      </div>
    );

  const peak = Math.max(...buckets.map(totalOf));
  // Room above the highest bar for the segments drawn higher than their value.
  const scale = (height - 6) / peak;
  const segments = (b: HistogramBucket) => {
    let y = height;
    return levels.map(({ key }) => {
      if (b[key] === 0) return null;
      // One error among thousands of lines still shows.
      const h = Math.max(1, b[key] * scale);
      y -= h;
      return (
        <rect
          key={key}
          className={`seg-${key}`}
          x="8%"
          y={y}
          width="84%"
          height={h}
          fill={key === "none" ? `url(#${hatch})` : undefined}
        />
      );
    });
  };
  const focusBar = (bar: Element, i: number) => {
    const to = Math.min(count - 1, Math.max(0, i));
    (bar.parentElement!.children[to] as SVGElement).focus();
  };
  const shown = active !== undefined && active < count ? active : undefined;

  return (
    <div>
      {head}
      <div
        ref={plot}
        className={onSelect ? "plot plot-select" : "plot"}
        style={{ height }}
        role="group"
        aria-label="Lines over time"
        onPointerDown={(e) => {
          if (!onSelect || e.button !== 0) return;
          const at = indexAt(e.currentTarget, e.clientX, count);
          setDrag({ buckets, from: at, to: at });
        }}
        // The pointer needs no focus, which would draw its ring on a bar.
        onMouseDown={(e) => e.preventDefault()}
        onPointerMove={(e) =>
          setActive(indexAt(e.currentTarget, e.clientX, count))
        }
        onPointerLeave={() => setActive(undefined)}
      >
        {gridOf(peak).map((n) => (
          <div key={n} className="gridline" style={{ bottom: n * scale }}>
            <span>{fmt(n)}</span>
          </div>
        ))}
        <svg className="bars">
          <defs>
            <pattern
              id={hatch}
              width="4"
              height="4"
              patternUnits="userSpaceOnUse"
              patternTransform="rotate(45)"
            >
              <rect className="hatch" width="1.5" height="4" />
            </pattern>
          </defs>
          <g>
            {buckets.map((b, i) => {
              const counts = levels
                .filter(({ key }) => b[key] > 0)
                .map(({ key, label }) => `${fmt(b[key])} ${label}`);
              return (
                <g
                  key={i}
                  className={i === shown && !drag ? "bar on" : "bar"}
                  role={onSelect ? "button" : "img"}
                  aria-label={`${rangeText(startOf(i), endOf(i), " to ")}: ${
                    counts.join(", ") || "no lines"
                  }`}
                  tabIndex={i === Math.min(stop, count - 1) ? 0 : -1}
                  onFocus={() => {
                    setActive(i);
                    setStop(i);
                  }}
                  onBlur={() => setActive(undefined)}
                  onClick={(e) => {
                    // A screen reader's click; the pointer's was a drag over
                    // one bar.
                    if (e.detail === 0) select(i, i);
                  }}
                  onKeyDown={(e) => {
                    const { key, currentTarget: bar } = e;
                    if (key === "Enter" || key === " ") select(i, i);
                    else if (key === "ArrowLeft") focusBar(bar, i - 1);
                    else if (key === "ArrowRight") focusBar(bar, i + 1);
                    else if (key === "Home") focusBar(bar, 0);
                    else if (key === "End") focusBar(bar, count - 1);
                    else return;
                    e.preventDefault();
                  }}
                >
                  {/* Its own viewport: the hatch keeps its shape at any
                      width. */}
                  <svg
                    x={percent(i / count)}
                    width={percent(1 / count)}
                    height={height}
                  >
                    <rect className="slot" width="100%" height="100%" />
                    {segments(b)}
                  </svg>
                </g>
              );
            })}
          </g>
        </svg>
        {drag && (
          <Band
            from={Math.min(drag.from, drag.to) / count}
            to={(Math.max(drag.from, drag.to) + 1) / count}
            text={rangeText(
              startOf(Math.min(drag.from, drag.to)),
              endOf(Math.max(drag.from, drag.to)),
            )}
          />
        )}
        {!drag && shown !== undefined && (
          <Tip
            bucket={buckets[shown]}
            text={rangeText(startOf(shown), endOf(shown))}
            // On the side with more room.
            style={
              shown >= count / 2
                ? { right: percent((count - shown) / count) }
                : { left: percent((shown + 1) / count) }
            }
          />
        )}
      </div>
      {axis}
    </div>
  );
}

// Band is the selection while it is made, from and to as parts of the width.
function Band({ from, to, text }: { from: number; to: number; text: string }) {
  return (
    <div
      className={from > 0.5 ? "band band-end" : "band"}
      style={{ left: percent(from), width: percent(to - from) }}
    >
      <div className="band-hint">
        <b>{text}</b>
        {sep}release to set the time range
      </div>
    </div>
  );
}

// Tip repeats what the bar's label says.
function Tip({
  bucket,
  text,
  style,
}: {
  bucket: HistogramBucket;
  text: string;
  style: { left?: string; right?: string };
}) {
  return (
    <div className="tip" style={style} aria-hidden="true">
      <div className="tip-head">{text}</div>
      <div className="tip-row">
        <span>lines</span>
        <b>{fmt(totalOf(bucket))}</b>
      </div>
      {levels.map(({ key, label }) => (
        <div key={key} className={bucket[key] ? "tip-row" : "tip-row zero"}>
          <span>
            <i className={`sw sw-${key}`} />
            {label}
          </span>
          <b>{fmt(bucket[key])}</b>
        </div>
      ))}
    </div>
  );
}
