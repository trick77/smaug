// What the charts share in numbers: their width, ticks, outlines and label
// places.
import { useCallback, useState } from "react";

import { lastOf } from "../../stats";
import { dayOf, pad } from "../Histogram";

// Where there is no layout, as in tests.
const fallbackWidth = 800;

// useWidth is the width of the element ref is put on.
export function useWidth() {
  const [width, setWidth] = useState(fallbackWidth);
  const ref = useCallback((el: HTMLElement | null) => {
    if (!el) return;
    const measure = () => setWidth(el.clientWidth || fallbackWidth);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);
  return [ref, width] as const;
}

// A coordinate, short enough to read in the markup.
export const px = (n: number) => +n.toFixed(2);

// yTicks is round values from 0 to the first one at or above max, about three
// of them; whole ones for counts.
export function yTicks(max: number, whole = false): number[] {
  const top = max > 0 ? max : 1;
  const rough = whole ? Math.max(1, top / 3) : top / 3;
  const ten = 10 ** Math.floor(Math.log10(rough));
  const step = [1, 2, 2.5, 3, 4, 5, 10]
    .map((f) => +(f * ten).toPrecision(6))
    .find((s) => s >= rough * 0.999 && (!whole || Number.isInteger(s)))!;
  const count = Math.ceil(top / step - 1e-9);
  return Array.from(
    { length: count + 1 },
    (_, i) => +(i * step).toPrecision(6),
  );
}

export type TimeTick = { at: number; label: string };

const hour = 3_600_000;

// timeTicks is a handful of round local times from start to end, at as parts
// of the width, each with room for its label.
export function timeTicks(
  start: number,
  end: number,
  width: number,
): TimeTick[] {
  const hours = (end - start) / hour;
  const steps =
    hours <= 48
      ? [1, 2, 4, 6, 12]
      : hours <= 240
        ? [24, 48, 96]
        : [120, 240, 360];
  const room = hours <= 48 ? 92 : 62;
  const step = steps.find((s) => (width * s) / hours >= room) ?? lastOf(steps);
  const first = new Date(start);
  const ticks: TimeTick[] = [];
  let before = "";
  let last = start - 1;
  // Counted on the wall clock from midnight, so that a change to or from
  // summer time does not shift the later ones.
  for (let i = 0; ; i++) {
    const time = new Date(
      first.getFullYear(),
      first.getMonth(),
      first.getDate(),
      i * step,
    );
    const at = time.getTime();
    if (at >= end) return ticks;
    if (at <= last) continue;
    last = at;
    const day = dayOf(time);
    const clock = `${pad(time.getHours())}:${pad(time.getMinutes())}`;
    const dated = day === before ? clock : `${day} ${clock}`;
    before = day;
    ticks.push({
      at: (at - start) / (end - start),
      label: step < 24 ? dated : day,
    });
  }
}

// spread moves labels at the heights ys apart, inside lo to hi.
export function spread(
  ys: number[],
  gap: number,
  lo: number,
  hi: number,
): number[] {
  const order = ys.map((_, i) => i).sort((a, b) => ys[a] - ys[b]);
  const placed = ys.map((y) => Math.min(hi, Math.max(lo, y)));
  for (let k = 1; k < order.length; k++)
    placed[order[k]] = Math.max(placed[order[k]], placed[order[k - 1]] + gap);
  let limit = hi;
  for (const i of [...order].reverse()) {
    placed[i] = Math.min(placed[i], limit);
    limit = placed[i] - gap;
  }
  return placed;
}

// topRound is a column: square at the baseline, round at its top.
export function topRound(x: number, y: number, w: number, h: number): string {
  const r = Math.max(0, Math.min(4, w / 2, h));
  return (
    `M${px(x)},${px(y + h)}V${px(y + r)}Q${px(x)},${px(y)} ${px(x + r)},${px(y)}` +
    `H${px(x + w - r)}Q${px(x + w)},${px(y)} ${px(x + w)},${px(y + r)}V${px(y + h)}Z`
  );
}

// rightRound is a bar: square at its start, round at its end.
export function rightRound(x: number, y: number, w: number, h: number): string {
  const r = Math.max(0, Math.min(4, h / 2, w));
  return (
    `M${px(x)},${px(y)}H${px(x + w - r)}Q${px(x + w)},${px(y)} ${px(x + w)},${px(y + r)}` +
    `V${px(y + h - r)}Q${px(x + w)},${px(y + h)} ${px(x + w - r)},${px(y + h)}H${px(x)}Z`
  );
}

// indexIn is the band of count at x in a plot from left, undefined beside it.
export function indexIn(
  x: number,
  left: number,
  width: number,
  count: number,
): number | undefined {
  if (x < left || x > left + width) return undefined;
  return Math.min(count - 1, Math.floor(((x - left) / width) * count));
}

// columnWidth leaves 2px between columns, 1px where they are thin.
export const columnWidth = (band: number) =>
  Math.min(24, Math.max(1, band - (band >= 6 ? 2 : 1)));

// The heatmap's one hue, from the panel's dark to a warm light.
const ramp = [
  [38, 37, 35],
  [78, 72, 63],
  [133, 124, 110],
  [191, 178, 156],
  [236, 226, 208],
];

// heatColor is the ramp's colour at a part from 0 to 1.
export function heatColor(part: number): string {
  const at = Math.max(0, Math.min(1, part)) * (ramp.length - 1);
  const i = Math.min(ramp.length - 2, Math.floor(at));
  const mix = ramp[i].map((v, k) =>
    Math.round(v + (ramp[i + 1][k] - v) * (at - i)),
  );
  return `rgb(${mix.join(",")})`;
}
