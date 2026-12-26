import { fireEvent, render, screen } from "@testing-library/react";

import type { HistogramBucket } from "../api/client";
import { Histogram, rangeText } from "./Histogram";
import { Sparkline } from "./Sparkline";

beforeEach(() => {
  vi.useFakeTimers({
    toFake: ["Date"],
    now: Date.parse("2026-12-26T12:00:00Z"),
  });
  // jsdom has no layout: every element is 100 wide, 10 per bar below.
  vi.spyOn(Element.prototype, "getBoundingClientRect").mockReturnValue(
    new DOMRect(0, 0, 100, 128),
  );
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

const halfHour = 1800;
const first = Date.parse("2026-12-25T21:00:00Z");
const timeOf = (i: number) =>
  new Date(first + i * halfHour * 1000).toISOString();

// Ten half hours from 22:00 local time on.
function bucketsOf(counts: Record<number, Partial<HistogramBucket>>) {
  return Array.from({ length: 10 }, (_, i) => ({
    time: timeOf(i),
    error: 0,
    warn: 0,
    info: 0,
    debug: 0,
    none: 0,
    ...counts[i],
  }));
}

const busy = bucketsOf({
  0: { error: 12, warn: 3 },
  1: { info: 1400, none: 1 },
  2: { warn: 2 },
});

const bars = () => screen.getAllByRole("button");
const plot = () => screen.getByRole("group", { name: "Lines over time" });

test("stacks a bar per step, labelled, with totals per level", () => {
  const { container } = render(
    <Histogram buckets={busy} stepSeconds={halfHour} />,
  );
  const all = screen.getAllByRole("img");
  expect(all.map((b) => b.getAttribute("aria-label")).slice(0, 4)).toEqual([
    "25 Dec 22:00 to 22:30: 12 error, 3 warn",
    "25 Dec 22:30 to 23:00: 1,400 info, 1 no level",
    "25 Dec 23:00 to 23:30: 2 warn",
    "25 Dec 23:30 to 26 Dec 00:00: no lines",
  ]);
  expect(all).toHaveLength(10);
  // One on top of the other, errors at the bottom.
  const [error, warn] = all[0].querySelectorAll("[class^=seg-]");
  expect(error).toHaveClass("seg-error");
  expect(warn).toHaveClass("seg-warn");
  const num = (el: Element, name: string) => Number(el.getAttribute(name));
  expect(num(error, "y") + num(error, "height")).toBeCloseTo(128);
  expect(num(warn, "y") + num(warn, "height")).toBeCloseTo(num(error, "y"));

  expect(container.querySelector(".hist-head")).toHaveTextContent(
    /^1,418 lines · 30 min per bar/,
  );
  expect(
    [...container.querySelectorAll(".legend > span")].map((s) => s.textContent),
  ).toEqual(["error 12", "warn 5", "info 1,400", "no level 1"]);
  expect(
    [...container.querySelectorAll(".axis span")].map((s) => s.textContent),
  ).toEqual(["25 Dec 22:00", "23:00", "26 Dec 00:00", "01:00", "02:00"]);
  expect(
    [...container.querySelectorAll(".gridline")].map((s) => s.textContent),
  ).toEqual(["600", "1,200"]);
  // Nothing to select for.
  fireEvent.pointerDown(plot(), { clientX: 25 });
  expect(container.querySelector(".band")).toBeNull();
  expect(plot()).not.toHaveClass("plot-select");
});

test.each([
  [1, "1 s"],
  [90, "90 s"],
  [1440, "24 min"],
  [10_800, "3 h"],
  [86_400, "1 d"],
])("a step of %d seconds is %s per bar", (stepSeconds, text) => {
  render(<Histogram buckets={busy} stepSeconds={stepSeconds} />);
  expect(screen.getByText(new RegExp(`\\b${text} per bar$`))).toBeVisible();
});

test("the tooltip follows the pointer and the focus", () => {
  const { container } = render(
    <Histogram buckets={busy} stepSeconds={halfHour} onSelect={vi.fn()} />,
  );
  const tip = () => container.querySelector(".tip");
  expect(tip()).toBeNull();
  fireEvent.pointerMove(plot(), { clientX: 5 });
  expect(tip()).toHaveTextContent(
    "25 Dec 22:00 – 22:30lines15error12warn3info0debug0no level0",
  );
  fireEvent.pointerLeave(plot());
  expect(tip()).toBeNull();
  fireEvent.focus(bars()[9]);
  expect(tip()).toHaveTextContent("26 Dec 02:30 – 03:00");
  fireEvent.blur(bars()[9]);
  expect(tip()).toBeNull();
});

test("the arrow keys walk the bars, Enter and Space select one", () => {
  const onSelect = vi.fn();
  render(
    <Histogram buckets={busy} stepSeconds={halfHour} onSelect={onSelect} />,
  );
  // One tab stop for all of them.
  expect(bars().map((b) => b.getAttribute("tabindex"))).toEqual([
    "0",
    ...Array.from({ length: 9 }, () => "-1"),
  ]);
  const press = (key: string) =>
    fireEvent.keyDown(document.activeElement!, { key });
  bars()[0].focus();
  press("ArrowLeft");
  expect(bars()[0]).toHaveFocus();
  press("ArrowRight");
  expect(bars()[1]).toHaveFocus();
  expect(bars()[1]).toHaveAttribute("tabindex", "0");
  press("Enter");
  expect(onSelect).toHaveBeenLastCalledWith(timeOf(1), timeOf(2));
  press("End");
  press(" ");
  expect(onSelect).toHaveBeenLastCalledWith(timeOf(9), timeOf(10));
  press("Home");
  expect(bars()[0]).toHaveFocus();
  press("a");
  expect(onSelect).toHaveBeenCalledTimes(2);
});

test("a drag selects the bars it crossed, in either direction", () => {
  const onSelect = vi.fn();
  const { container } = render(
    <Histogram buckets={busy} stepSeconds={halfHour} onSelect={onSelect} />,
  );
  fireEvent.pointerDown(plot(), { clientX: 25 });
  fireEvent.pointerMove(window, { clientX: 45 });
  const band = container.querySelector<HTMLElement>(".band")!;
  expect(band).toHaveTextContent(
    /^25 Dec 23:00 – 26 Dec 00:30 · release to set the time range$/,
  );
  expect(band.style.left).toBe("20%");
  expect(parseFloat(band.style.width)).toBeCloseTo(30);
  expect(onSelect).not.toHaveBeenCalled();
  fireEvent.pointerUp(window, { clientX: 45 });
  expect(onSelect).toHaveBeenLastCalledWith(timeOf(2), timeOf(5));
  expect(container.querySelector(".band")).toBeNull();

  // Released outside of the chart.
  fireEvent.pointerDown(plot(), { clientX: 25 });
  fireEvent.pointerUp(window, { clientX: -40 });
  expect(onSelect).toHaveBeenLastCalledWith(timeOf(0), timeOf(3));

  // A click.
  fireEvent.pointerDown(plot(), { clientX: 71 });
  fireEvent.pointerUp(window, { clientX: 71 });
  fireEvent.click(bars()[7], { detail: 1 });
  expect(onSelect).toHaveBeenLastCalledWith(timeOf(7), timeOf(8));
  expect(onSelect).toHaveBeenCalledTimes(3);
  // A screen reader's click, without a pointer.
  fireEvent.click(bars()[8]);
  expect(onSelect).toHaveBeenLastCalledWith(timeOf(8), timeOf(9));
});

test("Escape, another button and new data select nothing", () => {
  const onSelect = vi.fn();
  const props = { stepSeconds: halfHour, onSelect };
  const { rerender } = render(<Histogram buckets={busy} {...props} />);
  fireEvent.pointerDown(plot(), { clientX: 25 });
  fireEvent.keyDown(window, { key: "Escape" });
  fireEvent.pointerUp(window, { clientX: 45 });
  fireEvent.pointerDown(plot(), { clientX: 25, button: 2 });
  fireEvent.pointerUp(window, { clientX: 45, button: 2 });
  fireEvent.pointerDown(plot(), { clientX: 25 });
  rerender(<Histogram buckets={[...busy]} {...props} />);
  fireEvent.pointerUp(window, { clientX: 45 });
  expect(onSelect).not.toHaveBeenCalled();
});

test("no lines: the same height, nothing to select", () => {
  const { rerender } = render(
    <Histogram
      buckets={bucketsOf({})}
      stepSeconds={halfHour}
      onSelect={vi.fn()}
    />,
  );
  expect(screen.getByText("No lines in this range")).toHaveStyle({
    height: "128px",
  });
  expect(screen.getByText("0 lines")).toBeInTheDocument();
  expect(screen.getByText("25 Dec 22:00")).toBeInTheDocument();
  expect(screen.queryByRole("button")).toBeNull();
  rerender(<Histogram buckets={[]} stepSeconds={halfHour} />);
  expect(screen.getByText("No lines in this range")).toBeInTheDocument();
});

test("a sparkline fills its height from the floor on", () => {
  const heights = () =>
    [...screen.getByRole("img").querySelectorAll("rect:not(.base)")].map((r) =>
      Number(r.getAttribute("height")),
    );
  const { rerender } = render(
    <Sparkline values={[5, 0, 1]} floor={10} label="Errors per hour" />,
  );
  expect(screen.getByRole("img", { name: "Errors per hour" })).toHaveClass(
    "spark-bad",
  );
  expect(heights()).toEqual([10, 2]);
  rerender(<Sparkline values={[5, 20]} floor={10} tone="muted" label="x" />);
  expect(screen.getByRole("img")).toHaveClass("spark-muted");
  expect(heights()).toEqual([5, 20]);
  rerender(<Sparkline values={[]} label="x" />);
  expect(heights()).toEqual([]);
});

test("a range names seconds and years only where needed", () => {
  const text = (from: string, to: string) =>
    rangeText(new Date(from), new Date(to));
  expect(text("2026-12-25T13:24:00Z", "2026-12-25T14:12:00Z")).toBe(
    "25 Dec 14:24 – 15:12",
  );
  expect(text("2026-12-25T13:24:00Z", "2026-12-25T13:24:30Z")).toBe(
    "25 Dec 14:24:00 – 14:24:30",
  );
  expect(text("2026-12-25T13:24:37.9Z", "2026-12-25T13:54:37.9Z")).toBe(
    "25 Dec 14:24 – 14:54",
  );
  expect(text("2025-12-31T13:00:00Z", "2026-01-01T13:00:00Z")).toBe(
    "31 Dec 2025 14:00 – 1 Jan 14:00",
  );
});
