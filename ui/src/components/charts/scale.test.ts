import { limitShown } from "./AreaChart";
import { runs } from "./LineChart";
import { columnWidth, indexIn, spread, timeTicks, yTicks } from "./scale";

test("y ticks are round and reach the maximum", () => {
  expect(yTicks(1_400_000)).toEqual([0, 500_000, 1_000_000, 1_500_000]);
  expect(yTicks(8.3)).toEqual([0, 3, 6, 9]);
  expect(yTicks(0)).toEqual([0, 0.4, 0.8, 1.2]);
  // No line is a third of one.
  expect(yTicks(0, true)).toEqual([0, 1]);
  expect(yTicks(7, true)).toEqual([0, 3, 6, 9]);
});

test("time ticks stand on local midnights across a clock change", () => {
  const start = Date.parse("2026-10-22T10:00:00Z");
  const end = Date.parse("2026-10-29T10:00:00Z");
  const ticks = timeTicks(start, end, 800);
  expect(ticks.map((t) => t.label)).toEqual([
    "23 Oct",
    "24 Oct",
    "25 Oct",
    "26 Oct",
    "27 Oct",
    "28 Oct",
    "29 Oct",
  ]);
  const last = new Date(start + ticks[6].at * (end - start));
  expect(last.getHours()).toBe(0);
  // Little room: every other day.
  expect(timeTicks(start, end, 300)).toHaveLength(3);
});

test("time ticks of a day name the day where it changes", () => {
  const start = Date.parse("2026-12-26T16:00:00Z");
  const ticks = timeTicks(start, start + 86_400_000, 400);
  expect(ticks.map((t) => t.label)).toEqual([
    "26 Dec 18:00",
    "27 Dec 00:00",
    "06:00",
    "12:00",
  ]);
});

test("labels keep apart and inside", () => {
  expect(spread([50, 10], 16, 0, 100)).toEqual([50, 10]);
  expect(spread([50, 48, 49], 10, 0, 100)).toEqual([68, 48, 58]);
  expect(spread([99, 98], 10, 0, 100)).toEqual([100, 90]);
});

test("the band under the pointer", () => {
  expect(indexIn(39, 40, 100, 10)).toBeUndefined();
  expect(indexIn(40, 40, 100, 10)).toBe(0);
  expect(indexIn(140, 40, 100, 10)).toBe(9);
  expect(indexIn(141, 40, 100, 10)).toBeUndefined();
});

test("columns are at most 24 wide with a gap between", () => {
  expect(columnWidth(60)).toBe(24);
  expect(columnWidth(10)).toBe(8);
  expect(columnWidth(3.5)).toBe(2.5);
});

test("a line splits at its gaps", () => {
  expect(runs([null, 1, 2, null, 3, null])).toEqual([[1, 2], [4]]);
});

test("the disk limit shows only near the size", () => {
  expect(limitShown([3, 5], 10)).toBe(10);
  expect(limitShown([3, 5], 11)).toBeUndefined();
  expect(limitShown([3, 5], 0)).toBeUndefined();
});
