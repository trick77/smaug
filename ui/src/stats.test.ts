import type { HistogramBucket } from "./api/client";
import {
  bytesText,
  commonVersion,
  compact,
  durationText,
  foldHours,
  foldLocalDays,
  foldWeekHour,
  hoursToday,
  linesToday,
  median,
  movingAverage,
  movingMedian,
  percentText,
  rateText,
  shareOf,
  signedText,
  spanText,
  topWithOther,
  totalOf,
  uptimeText,
  wholePercent,
} from "./stats";

const bucket = (time: string, info: number): HistogramBucket => ({
  time,
  error: 0,
  warn: 0,
  info,
  debug: 0,
  none: 0,
});

// hours is one bucket per hour since start.
const hours = (start: string, infos: number[]) =>
  infos.map((info, i) =>
    bucket(new Date(Date.parse(start) + i * 3_600_000).toISOString(), info),
  );

const levels = { error: 1, warn: 2, info: 30, debug: 4, none: 3 };

test("medians and moving lines", () => {
  expect(median([])).toBe(0);
  expect(median([10, 9, 100])).toBe(10);
  expect(median([4, 1, 3, 2])).toBe(2.5);
  expect(movingAverage([2, 4, 6, 20], 2)).toEqual([2, 3, 5, 13]);
  expect(movingMedian([1, 9, 2, 100, 3], 3)).toEqual([1, 5, 2, 9, 3]);
});

test("a bucket's total counts the visible levels only", () => {
  expect(totalOf(levels)).toBe(40);
  expect(totalOf(levels, ["error", "none"])).toBe(4);
  expect(totalOf(levels, [])).toBe(0);
  expect(shareOf(levels, "warn")).toBe(5);
  expect(shareOf(bucket("2026-12-27T00:00:00Z", 0), "warn")).toBeNull();
});

// Long after every bucket.
const later = Date.parse("2027-01-10T00:00:00Z");

test("weekday and hour are local ones, a cell is the mean of its hours", () => {
  // Sunday 23:00 UTC is Monday 00:00 in Zurich.
  const cells = foldWeekHour(
    [
      bucket("2026-12-20T23:00:00Z", 10),
      bucket("2026-12-22T13:00:00Z", 7),
      bucket("2026-12-27T23:00:00Z", 20),
    ],
    later,
  );
  expect(cells).toHaveLength(7);
  expect(cells[0]).toHaveLength(24);
  expect(cells[0][0]).toBe(15);
  expect(cells[1][14]).toBe(7);
  expect(cells[6][23]).toBeNull();
});

test("a day the clock changes has an hour twice or not at all", () => {
  // Sunday 25 October 2026: 02:00 comes twice.
  const autumn = foldWeekHour(
    hours("2026-10-24T22:00:00Z", [1, 1, 10, 20, 1]),
    later,
  );
  expect(autumn[6].slice(0, 5)).toEqual([1, 1, 15, 1, null]);
  // Sunday 29 March 2026: 02:00 is skipped.
  const spring = foldWeekHour(
    hours("2026-03-28T23:00:00Z", [1, 2, 3, 4]),
    later,
  );
  expect(spring[6].slice(0, 5)).toEqual([1, 2, null, 3, 4]);
});

test("the running hour and those before the first line are no silence", () => {
  // Monday from local midnight, the fifth hour still running at 04:59.
  const hourly = hours("2026-12-20T23:00:00Z", [0, 0, 8, 0, 3]);
  const at = Date.parse("2026-12-21T03:59:00Z");
  expect(foldWeekHour(hourly, at)[0].slice(0, 6)).toEqual([
    null,
    null,
    8,
    0,
    null,
    null,
  ]);
  expect(foldWeekHour(hourly, at + 60_000)[0][4]).toBe(3);
  expect(foldWeekHour(hours("2026-12-20T23:00:00Z", [0, 0]), later)[0][0]).toBe(
    null,
  );
});

test("hourly counts fold into local days, a long one too", () => {
  // From Saturday 23:00 local over the 25 hours of 25 October.
  const days = foldLocalDays(
    "2026-10-24T21:00:00Z",
    Array.from({ length: 27 }, () => 1),
  );
  expect(days.map((d) => [d.day.getDate(), d.count])).toEqual([
    [24, 1],
    [25, 25],
    [26, 1],
  ]);
  expect(foldLocalDays("2026-10-24T21:00:00Z", [])).toEqual([]);
});

test("lines today compare with yesterday's same hours", () => {
  // Yesterday 100 an hour, today 50, from local midnight on.
  const hourly = hours("2026-12-25T23:00:00Z", [
    ...Array<number>(24).fill(100),
    ...Array<number>(3).fill(50),
  ]);
  // 03:00 local: three whole hours.
  expect(linesToday(hourly, new Date("2026-12-27T02:00:00Z"))).toEqual({
    today: 150,
    yesterdaySameHour: 300,
  });
  // 02:15: a quarter of the third.
  expect(linesToday(hourly, new Date("2026-12-27T01:15:00Z"))).toEqual({
    today: 150,
    yesterdaySameHour: 225,
  });
  expect(linesToday([], new Date("2026-12-27T01:15:00Z"))).toEqual({
    today: 0,
    yesterdaySameHour: 0,
  });
});

test("half hours fold into whole ones, a gap stays one", () => {
  const start = new Date("2026-12-26T23:00:00Z");
  const folded = foldHours(
    [
      { ...bucket("2026-12-26T23:00:00Z", 1), error: 2 },
      { ...bucket("2026-12-26T23:30:00Z", 10), error: 3 },
      bucket("2026-12-27T01:30:00Z", 7),
    ],
    start,
  );
  expect(folded).toEqual([
    { ...bucket("2026-12-26T23:00:00.000Z", 11), error: 5 },
    bucket("2026-12-27T01:00:00.000Z", 7),
  ]);
  const hourly = hours("2026-12-26T23:00:00Z", [1, 2, 3]);
  expect(foldHours(hourly, start).map((b) => b.info)).toEqual([1, 2, 3]);
  expect(foldHours([], start)).toEqual([]);
});

test("today's hours leave out yesterday's and the running one", () => {
  const hourly = hours("2026-12-26T21:00:00Z", [9, 9, 1, 2, 3]);
  expect(hoursToday(hourly, new Date("2026-12-27T01:59:00Z"))).toEqual([1, 2]);
  expect(hoursToday(hourly, new Date("2026-12-27T02:00:00Z"))).toEqual([
    1, 2, 3,
  ]);
  expect(hoursToday(hourly, new Date("2026-12-26T23:10:00Z"))).toEqual([]);
});

test("the rest is one more row", () => {
  const rows = ["a", "b", "c", "d"].map((name) => ({ name, ...levels }));
  expect(topWithOther(rows, 4)).toHaveLength(4);
  const top = topWithOther(rows, 2);
  expect(top.map((r) => [r.name, r.other])).toEqual([
    ["a", false],
    ["b", false],
    ["Other (2)", true],
  ]);
  expect(top[2]).toMatchObject({ error: 2, warn: 4, info: 60, none: 6 });
});

test("the common version is the most frequent, the hub's among equals", () => {
  expect(commonVersion(["1", "2", "2", "", "", ""], "1")).toBe("2");
  expect(commonVersion(["1", "2"], "2")).toBe("2");
  expect(commonVersion(["1", "2"], "3")).toBe("1");
  expect(commonVersion([""], "1")).toBe("");
});

test.each([
  [compact(0), "0"],
  [compact(1284), "1,284"],
  [compact(9999), "9,999"],
  [compact(9999.6), "10K"],
  [compact(12_900), "12.9K"],
  [compact(782_400), "782K"],
  [compact(999_950), "1M"],
  [compact(281_400_000), "281M"],
  [bytesText(512), "512 B"],
  [bytesText(829_707_737), "830 MB"],
  [bytesText(41_200_000_000), "41.2 GB"],
  [durationText(800), "800 ms"],
  [durationText(6300), "6.3 s"],
  [durationText(102_400), "1.7 min"],
  [durationText(1_638_400), "27 min"],
  [durationText(11_520_000), "3 h 12 min"],
  [durationText(482_400_000), "5 d 14 h"],
  [durationText(2_592_000_000), "30 d"],
  [uptimeText(20_000), "under 1 min"],
  [uptimeText(330_000), "5 min"],
  [spanText(1800), "30 min"],
  [spanText(7200), "2 h"],
  [spanText(86_400), "24 h"],
  [spanText(604_800), "7 d"],
  [rateText(0), "0"],
  [rateText(0.001), "<0.01"],
  [rateText(0.095), "0.1"],
  [rateText(4.26), "4.3"],
  [rateText(117.4), "117"],
  [percentText(0.612), "0.61 %"],
  [percentText(12.34), "12.3 %"],
  [wholePercent(1, 1000), "<1 %"],
  [wholePercent(1, 3), "33 %"],
  [wholePercent(0, 0), "0 %"],
  [signedText(-2.84, 1), "−2.8"],
  [signedText(12, 0), "+12"],
  [signedText(-0.01, 1), "0.0"],
])("%s", (text, want) => {
  expect(text).toBe(want);
});
