// The Statistics page's sums and texts, without anything drawn. Days and hours
// are the browser's: the hub sends whole hours, each counts where it starts.
import type { HistogramBucket, LevelTotals } from "./api/client";

export type LevelKey = keyof LevelTotals;

// From the bottom of a column to its top, as in the histogram.
export const levels: { key: LevelKey; label: string }[] = [
  { key: "error", label: "error" },
  { key: "warn", label: "warn" },
  { key: "info", label: "info" },
  { key: "debug", label: "debug" },
  { key: "none", label: "no level" },
];
const allLevels = levels.map((l) => l.key);

const minute = 60_000;
const hour = 60 * minute;
const day = 24 * hour;

export const sum = (values: number[]) => values.reduce((s, v) => s + v, 0);

// lastOf is the last of a list that has one.
export const lastOf = <T>(list: readonly T[]): T => list[list.length - 1];

// median is 0 without values.
export function median(values: number[]): number {
  if (values.length === 0) return 0;
  const sorted = [...values].sort((a, b) => a - b);
  const mid = sorted.length >> 1;
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
}

const moving = (
  values: number[],
  window: number,
  of: (part: number[]) => number,
) => values.map((_, i) => of(values.slice(Math.max(0, i - window + 1), i + 1)));

// movingAverage is, per value, the mean of the window values ending with it:
// of fewer at the start.
export const movingAverage = (values: number[], window: number) =>
  moving(values, window, (part) => sum(part) / part.length);

export const movingMedian = (values: number[], window: number) =>
  moving(values, window, median);

export const totalOf = (
  bucket: LevelTotals,
  visible: readonly LevelKey[] = allLevels,
) => sum(visible.map((key) => bucket[key]));

// shareOf is a level's percent of a bucket's lines, null without any.
export function shareOf(bucket: LevelTotals, level: LevelKey): number | null {
  const total = totalOf(bucket);
  return total > 0 ? (100 * bucket[level]) / total : null;
}

// firstFilled is the place of the first bucket with a line, the list's length
// without one. Before it the store held nothing yet: that is not silence.
export function firstFilled(buckets: HistogramBucket[]): number {
  const first = buckets.findIndex((b) => totalOf(b) > 0);
  return first < 0 ? buckets.length : first;
}

// foldWeekHour is the mean lines per hour by weekday, Monday first, and hour
// of day; null where no hour fell, as in the night the clock springs ahead.
// The hour still running at now and those before the first line do not count.
export function foldWeekHour(
  hourly: HistogramBucket[],
  now: number,
): (number | null)[][] {
  const cells = Array.from({ length: 7 }, () =>
    Array.from({ length: 24 }, () => ({ lines: 0, hours: 0 })),
  );
  for (const bucket of hourly.slice(firstFilled(hourly))) {
    const at = new Date(bucket.time);
    if (at.getTime() + hour > now) continue;
    const cell = cells[(at.getDay() + 6) % 7][at.getHours()];
    cell.lines += totalOf(bucket);
    cell.hours++;
  }
  return cells.map((row) =>
    row.map((c) => (c.hours > 0 ? c.lines / c.hours : null)),
  );
}

const midnight = (d: Date, days = 0) =>
  new Date(d.getFullYear(), d.getMonth(), d.getDate() + days);

// foldLocalDays sums counts, one per hour since start, by day.
export function foldLocalDays(
  start: string,
  hourlyCounts: number[],
): { day: Date; count: number }[] {
  const days: { day: Date; count: number }[] = [];
  hourlyCounts.forEach((count, i) => {
    const at = midnight(new Date(Date.parse(start) + i * hour));
    const last = days.length > 0 ? lastOf(days) : undefined;
    if (last?.day.getTime() === at.getTime()) last.count += count;
    else days.push({ day: at, count });
  });
  return days;
}

// foldHours sums buckets shorter than an hour into whole hours from start on.
export function foldHours(
  buckets: HistogramBucket[],
  start: Date,
): HistogramBucket[] {
  const hours: HistogramBucket[] = [];
  for (const b of buckets) {
    const n = Math.floor((Date.parse(b.time) - start.getTime()) / hour);
    hours[n] ??= {
      time: new Date(start.getTime() + n * hour).toISOString(),
      error: 0,
      warn: 0,
      info: 0,
      debug: 0,
      none: 0,
    };
    for (const key of allLevels) hours[n][key] += b[key];
  }
  return hours.filter(Boolean);
}

// hoursToday is the lines of each hour since midnight, without the one still
// running: it would read as a drop.
export function hoursToday(hourly: HistogramBucket[], now: Date): number[] {
  const start = midnight(now).getTime();
  return hourly
    .filter((b) => {
      const at = Date.parse(b.time);
      return at >= start && at + hour <= now.getTime();
    })
    .map((b) => totalOf(b));
}

// linesToday counts the lines since midnight, and yesterday's of the same
// hours: of one still running, the part that has passed.
export function linesToday(hourly: HistogramBucket[], now: Date) {
  const start = midnight(now).getTime();
  const before = midnight(now, -1).getTime();
  let today = 0;
  const passed = new Array<number>(24).fill(0);
  for (const bucket of hourly) {
    const at = Date.parse(bucket.time);
    if (at < start || at >= now.getTime()) continue;
    today += totalOf(bucket);
    passed[new Date(at).getHours()] = Math.min(1, (now.getTime() - at) / hour);
  }
  let yesterday = 0;
  for (const bucket of hourly) {
    const at = Date.parse(bucket.time);
    if (at >= before && at < start)
      yesterday += totalOf(bucket) * passed[new Date(at).getHours()];
  }
  return { today, yesterdaySameHour: Math.round(yesterday) };
}

// topWithOther is the first n rows and the rest's sum as one more.
export function topWithOther(
  rows: ({ name: string } & LevelTotals)[],
  n: number,
): ({ name: string; other: boolean } & LevelTotals)[] {
  const top = rows.slice(0, n).map((r) => ({ ...r, other: false }));
  const rest = rows.slice(n);
  if (rest.length === 0) return top;
  const of = (key: LevelKey) => sum(rest.map((r) => r[key]));
  return [
    ...top,
    {
      name: `Other (${rest.length})`,
      other: true,
      error: of("error"),
      warn: of("warn"),
      info: of("info"),
      debug: of("debug"),
      none: of("none"),
    },
  ];
}

// commonVersion is the agent version most hosts run, "" when none reported;
// among equally common ones preferred wins.
export function commonVersion(versions: string[], preferred: string): string {
  const counts = new Map<string, number>();
  for (const v of versions) if (v) counts.set(v, (counts.get(v) ?? 0) + 1);
  let common = "";
  for (const [v, n] of counts) {
    const most = counts.get(common) ?? 0;
    if (n > most || (n === most && v === preferred)) common = v;
  }
  return common;
}

export const full = (n: number) => Math.round(n).toLocaleString("en-US");

// scaled is n in the largest unit it fills, three digits at most.
function scaled(n: number, units: [number, string][]): string | undefined {
  // 999,950 already reads as one of the next unit.
  const unit = units.find(([size]) => Math.abs(n) >= size * 0.9995);
  if (!unit) return undefined;
  const v = n / unit[0];
  return v.toFixed(Math.abs(v) >= 99.95 ? 0 : 1).replace(/\.0$/, "") + unit[1];
}

// compact is a count, in full below 10,000: 1,284, 12.9K, 281M.
export function compact(n: number): string {
  const text =
    Math.abs(n) >= 9999.5 &&
    scaled(n, [
      [1e9, "B"],
      [1e6, "M"],
      [1e3, "K"],
    ]);
  return text || full(n);
}

export const byteUnits: [number, string][] = [
  [1e12, " TB"],
  [1e9, " GB"],
  [1e6, " MB"],
  [1e3, " KB"],
];

export const bytesText = (n: number) =>
  scaled(n, byteUnits) ?? `${Math.round(n)} B`;

// durationText names at most two units: "800 ms", "6.3 s", "3 h 12 min",
// "5 d 14 h".
export function durationText(ms: number): string {
  if (ms < 999.5) return `${Math.round(ms)} ms`;
  if (ms < 59_950) return `${+(ms / 1000).toFixed(1)} s`;
  if (ms < 10 * minute) return `${+(ms / minute).toFixed(1)} min`;
  const minutes = Math.floor(ms / minute);
  if (minutes < 60) return `${minutes} min`;
  const [size, name, small, smallName] =
    ms < day ? [hour, "h", minute, "min"] : [day, "d", hour, "h"];
  const rest = Math.floor((ms % size) / small);
  return `${Math.floor(ms / size)} ${name}${rest ? ` ${rest} ${smallName}` : ""}`;
}

// uptimeText counts whole minutes.
export const uptimeText = (ms: number) =>
  ms < minute ? "under 1 min" : durationText(Math.floor(ms / minute) * minute);

// spanText names a step or a window: "30 min", "24 h", "7 d".
export function spanText(seconds: number): string {
  if (seconds > 86_400 && seconds % 86_400 === 0)
    return `${seconds / 86_400} d`;
  return seconds % 3600 === 0 ? `${seconds / 3600} h` : `${seconds / 60} min`;
}

// rateText is lines per second: "37", "4.3", "0.1".
export function rateText(perSecond: number): string {
  if (perSecond >= 9.95) return compact(perSecond);
  if (perSecond > 0 && perSecond < 0.005) return "<0.01";
  return String(+perSecond.toFixed(perSecond < 1 ? 2 : 1));
}

export const percentText = (percent: number) =>
  `${percent.toFixed(percent < 10 ? 2 : 1)} %`;

// wholePercent is a part's share of a total.
export function wholePercent(part: number, total: number): string {
  const percent = total > 0 ? (100 * part) / total : 0;
  return percent > 0 && percent < 0.5 ? "<1 %" : `${Math.round(percent)} %`;
}

export function signedText(value: number, digits: number): string {
  const text = Math.abs(value).toFixed(digits);
  if (Number(text) === 0) return text;
  return `${value > 0 ? "+" : "−"}${text}`;
}
