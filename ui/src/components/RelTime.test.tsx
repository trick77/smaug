import { act, render, screen } from "@testing-library/react";

import { formatDateTime, relative, relativeShort, RelTime } from "./RelTime";

const at = Date.parse("2026-12-04T12:00:00Z");
const min = 60_000;
const ago = (ms: number) => relative(new Date(at - ms).toISOString(), at);

test("relative", () => {
  expect(ago(10_000)).toBe("just now");
  expect(ago(-5 * min)).toBe("just now");
  expect(ago(5 * min)).toBe("5 min ago");
  expect(ago(3 * 60 * min)).toBe("3 h ago");
  expect(ago(24 * 60 * min)).toBe("1 day ago");
  expect(ago(5 * 24 * 60 * min)).toBe("5 days ago");
  expect(relative("2026-10-01T10:00:00Z", at)).toBe("01.10.2026");
});

test("relativeShort", () => {
  const short = (ms: number) =>
    relativeShort(new Date(at - ms).toISOString(), at);
  expect(short(10_000)).toBe("just now");
  expect(short(4 * min)).toBe("4 min");
  expect(short(5 * 60 * min)).toBe("5 h");
  expect(short(24 * 60 * min)).toBe("1 day");
  expect(short(3 * 24 * 60 * min)).toBe("3 days");
  expect(short(30 * 24 * 60 * min)).toBe("04.11.2026");
});

test("dates are local", () => {
  expect(formatDateTime("2026-11-19T23:30:00Z")).toBe("20.11.2026 00:30");
});

test("RelTime ticks with the clock", () => {
  vi.useFakeTimers();
  try {
    vi.setSystemTime(at);
    const { unmount } = render(
      <RelTime at={new Date(at - 30_000).toISOString()} />,
    );
    expect(screen.getByText("just now")).toBeInTheDocument();
    act(() => {
      vi.advanceTimersByTime(2 * min);
    });
    expect(screen.getByText("2 min ago")).toBeInTheDocument();
    unmount();
  } finally {
    vi.useRealTimers();
  }
});
