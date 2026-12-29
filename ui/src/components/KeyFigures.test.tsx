import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";

import {
  getLogHistogram,
  getSystemStats,
  type SystemStats,
} from "../api/client";
import systemJson from "../test/fixtures/stats-system.json";
import { KeyFigures, useKeyFigures } from "./KeyFigures";

vi.mock("../api/client", () => ({
  getLogHistogram: vi.fn(),
  getSystemStats: vi.fn(),
}));

const loadSystem = vi.mocked(getSystemStats);
const loadLines = vi.mocked(getLogHistogram);

const minute = 60_000;
const system = (over: Partial<SystemStats> = {}): SystemStats => ({
  ...systemJson,
  logStore: {
    ...systemJson.logStore,
    at: new Date(Date.now() - 5 * minute).toISOString(),
  },
  ...over,
});

// lines is so many per half hour from yesterday's midnight on.
const lines = (counts: number[]) => ({
  start: "2026-12-25T23:00:00Z",
  end: "2026-12-27T13:05:00Z",
  stepSeconds: 1800,
  buckets: counts.map((info, i) => ({
    time: new Date(
      Date.parse("2026-12-25T23:00:00Z") + i * 30 * minute,
    ).toISOString(),
    error: 0,
    warn: 0,
    info,
    debug: 0,
    none: 0,
  })),
});

beforeEach(() => {
  // 14:05. The date only: waiting needs the real timers.
  vi.useFakeTimers({
    toFake: ["Date"],
    now: new Date("2026-12-27T13:05:00Z"),
  });
  loadSystem.mockReset().mockResolvedValue(system());
  // 60 lines an hour, 55 in the first five minutes of this one.
  loadLines
    .mockReset()
    .mockResolvedValue(lines([...Array<number>(76).fill(30), 55]));
});

afterEach(() => {
  vi.useRealTimers();
});

const tile = (name: string) => screen.getByRole("group", { name });
const Figures = ({ trigger }: { trigger: number }) => (
  <KeyFigures figures={useKeyFigures(trigger)} />
);
const loaded = async () => {
  const page = render(<Figures trigger={0} />);
  await waitFor(() =>
    expect(page.container.querySelector(".skeleton")).toBeNull(),
  );
  return page;
};

test("the figures, and a course where the hub knows one", async () => {
  await loaded();
  expect(
    screen.getAllByRole("group").map((g) => g.getAttribute("aria-label")),
  ).toEqual([
    "Hosts reporting",
    "Lines today",
    "Ingest rate now",
    "Agent requests",
    "Lines stored",
    "Store size on disk",
  ]);
  expect(tile("Hosts reporting")).toHaveTextContent("1 of 27 containers");
  // 14 hours of 60 and the 55, against 14 hours and a twelfth of one.
  expect(tile("Lines today")).toHaveTextContent(
    "895+5.9 % vs. yesterday by 14:05",
  );
  expect(tile("Ingest rate now")).toHaveTextContent("0.1lines/slast 6 h");
  expect(tile("Agent requests")).toHaveTextContent("84/minlast 6 h");
  expect(tile("Lines stored")).toHaveTextContent("4.8M30 d retention");
  expect(tile("Store size on disk")).toHaveTextContent(
    "830MB172 bytes per line",
  );
  const course = (name: string) => within(tile(name)).queryByRole("img");
  // The 14 whole hours of today.
  expect(
    course("Lines today")!
      .querySelector("polyline")!
      .getAttribute("points")!
      .split(" "),
  ).toHaveLength(14);
  expect(course("Ingest rate now")).toHaveAccessibleName(/last 6 hours/);
  expect(course("Agent requests")).toHaveAccessibleName(
    "Agent requests per minute, last 6 hours",
  );
  expect(course("Store size on disk")).toHaveAccessibleName(/last 30 days/);
  expect(course("Hosts reporting")).toBeNull();
  expect(course("Lines stored")).toBeNull();
  expect(loadLines).toHaveBeenCalledExactlyOnceWith(
    expect.objectContaining({
      start: "2026-12-25T23:00:00.000Z",
      end: "2026-12-27T13:05:00.000Z",
      level: "",
      muted: false,
    }),
  );
});

test("narrow screens drop the same tiles while loading, loaded and failed", async () => {
  const dropped = () =>
    screen
      .getAllByRole("group")
      .map((g) => /from-(\w+)/.exec(g.className)?.[1] ?? "");
  const want = ["", "", "tablet", "desktop", "desktop", "tablet"];
  const { container, unmount } = render(<Figures trigger={0} />);
  expect(container.querySelector(".skeleton")).not.toBeNull();
  expect(dropped()).toEqual(want);
  await waitFor(() => expect(container.querySelector(".skeleton")).toBeNull());
  expect(dropped()).toEqual(want);
  unmount();

  loadSystem.mockRejectedValue(new Error("database is locked"));
  await loaded();
  expect(dropped()).toEqual(want);
});

test("the two sources fail apart, a new trigger asks both again", async () => {
  loadLines.mockRejectedValueOnce(new Error("log store down"));
  const { rerender } = await loaded();
  expect(tile("Lines today")).toHaveTextContent("Lines today—");
  expect(tile("Lines stored")).toHaveTextContent("4.8M");

  loadSystem.mockRejectedValueOnce(new Error("database is locked"));
  rerender(<Figures trigger={1} />);
  await waitFor(() => expect(tile("Lines today")).toHaveTextContent("895"));
  // The last answer stays.
  expect(tile("Lines stored")).toHaveTextContent("4.8M");
  expect(loadSystem).toHaveBeenCalledTimes(2);
});

test.each([
  { what: "the count", load: loadLines, name: "Lines today", value: "895" },
  { what: "the hub", load: loadSystem, name: "Lines stored", value: "4.8M" },
])(
  "a failed refresh of $what says the figures are old, Retry asks for them",
  async ({ load, name, value }) => {
    const { rerender } = await loaded();
    expect(screen.queryByRole("alert")).toBeNull();
    load.mockRejectedValueOnce(new Error("log store down"));
    rerender(<Figures trigger={1} />);
    const note = await screen.findByRole("alert");
    expect(note).toHaveTextContent(
      "Could not load the key figures: log store down Showing the last data.",
    );
    expect(tile(name)).toHaveTextContent(value);
    fireEvent.click(within(note).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
    expect(load).toHaveBeenCalledTimes(3);
    // The other one did not fail.
    expect(loadLines.mock.calls.length + loadSystem.mock.calls.length).toBe(5);
  },
);

test("without the hub's figures the count stays", async () => {
  loadSystem.mockRejectedValue(new Error("database is locked"));
  await loaded();
  expect(tile("Lines today")).toHaveTextContent("895");
  expect(tile("Hosts reporting")).toHaveTextContent("Hosts reporting—");
  expect(tile("Agent requests")).toHaveTextContent("Agent requests—");
  // The dashes say so themselves.
  expect(screen.queryByRole("alert")).toBeNull();
});

test("a log store never read shows no figures, an old reading its time", async () => {
  loadSystem.mockResolvedValue(system({ logStore: null, samplesSince: null }));
  const { unmount } = await loaded();
  expect(tile("Lines stored")).toHaveTextContent("Lines stored—");
  expect(tile("Store size on disk")).toHaveTextContent("Store size on disk—");
  expect(tile("Ingest rate now")).toHaveTextContent("—nothing collected yet");
  expect(tile("Agent requests")).toHaveTextContent("—nothing collected yet");
  unmount();

  loadSystem.mockResolvedValue(
    system({
      logStore: { ...systemJson.logStore, at: "2026-11-01T11:00:00Z" },
    }),
  );
  await loaded();
  expect(tile("Lines stored")).toHaveTextContent("as of 01.11.2026 12:00");
  // On the one line there is: the tile stays as high.
  expect(tile("Lines stored").querySelectorAll(".tile-d")).toHaveLength(1);
});
