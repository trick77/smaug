import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";

import {
  getSystemStats,
  getVolumeStats,
  type SystemStats,
  type VolumeStats,
} from "../api/client";
import systemJson from "../test/fixtures/stats-system.json";
import volumeJson from "../test/fixtures/stats-volume.json";
import { StatisticsPage } from "./Statistics";

vi.mock("../api/client", async (original) => ({
  ...(await original<typeof import("../api/client")>()),
  getSystemStats: vi.fn(),
  getVolumeStats: vi.fn(),
}));

const loadSystem = vi.mocked(getSystemStats);
const loadVolume = vi.mocked(getVolumeStats);

const volume: VolumeStats = volumeJson;
const ago = (ms: number) => new Date(Date.now() - ms).toISOString();
const minute = 60_000;

// The clock as the example answers come: their last half hour is running.
const clock = "2026-12-27T15:50:00Z";

// The example answer, its ages counted back from the clock.
function system(over: Partial<SystemStats> = {}): SystemStats {
  return {
    ...systemJson,
    hub: { ...systemJson.hub, startedAt: ago(192.5 * minute) },
    logStore: { ...systemJson.logStore, at: ago(5 * minute) },
    ...over,
  };
}

beforeEach(() => {
  // The date only: waiting needs the real timers.
  vi.useFakeTimers({ toFake: ["Date"], now: new Date(clock) });
  window.history.replaceState(null, "", "/statistics?range=24h");
  loadSystem.mockReset().mockResolvedValue(system());
  loadVolume.mockReset().mockResolvedValue(volume);
});

afterEach(() => {
  vi.useRealTimers();
  window.history.replaceState(null, "", "/");
});

const region = (name: string) => screen.getByRole("region", { name });
const tile = (name: string) => screen.getByRole("group", { name });
const button = (name: string) => screen.getByRole("button", { name });
const chart = (section: string) => within(region(section)).getByRole("img");

// loaded waits for both answers.
async function loaded() {
  const page = render(<StatisticsPage />);
  await screen.findByText("0.6.0", { selector: ".is-main" });
  await screen.findByRole("img", { name: /^Lines over time/ });
  return page;
}

const sumOf = (buckets: VolumeStats["buckets"], none = true) =>
  buckets.reduce(
    (s, b) => s + b.error + b.warn + b.info + b.debug + (none ? b.none : 0),
    0,
  );
const drawn = volume.buckets.slice(volume.leadSteps);
const text = (n: number) => n.toLocaleString("en-US");

test("shows every section with its key figures", async () => {
  await loaded();
  expect(document.title).toMatch(/Statistics$/);
  expect(
    screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent),
  ).toEqual([
    "Lines over time",
    "Error and warning share",
    "Ingest delay",
    "When logs arrive",
    "Volume by app",
    "Volume by host",
    "Storage",
    "Patterns",
    "Pipeline",
  ]);

  expect(region("Versions")).toHaveTextContent(
    /Uptime 3 h 12 minVictoriaLogs v1\.56\.0Schema migration 3Agents 1 of 1 on 0\.6\.0/,
  );
  expect(tile("Lines stored")).toHaveTextContent("4.8M30 d retention");
  expect(tile("Lines today")).toHaveTextContent(/%.* vs\. yesterday by 16:50/);
  expect(tile("Ingest rate now")).toHaveTextContent("0.1lines/slast 6 h");
  expect(tile("Store size on disk")).toHaveTextContent(
    "830MB172 bytes per line",
  );
  expect(tile("Patterns")).toHaveTextContent("1689 new in 24 h, 4 muted");
  expect(tile("Hosts reporting")).toHaveTextContent("1 of 27 containers");

  // Without the steps that only feed the moving line.
  expect(region("Lines over time")).toHaveTextContent(
    `${text(sumOf(drawn))} lines · 30 min per column · peak `,
  );
  expect(chart("Error and warning share")).toHaveAccessibleName(/error 0\.\d+/);
  expect(region("Ingest delay")).toHaveTextContent(
    "median 800 ms · p95 6.4 s in 24 h",
  );
  expect(region("When logs arrive")).toHaveTextContent(
    "averaged over the last 7 d",
  );
  expect(region("Volume by app")).toHaveTextContent("3 apps");
  expect(region("Volume by host")).toHaveTextContent("2 hosts");
  expect(region("Storage")).toHaveTextContent("830 MB used≈ 14.6 MB more per");
  expect(region("Pipeline")).toHaveTextContent("Batches accepted2,874");
  expect(region("Pipeline")).toHaveTextContent("ECS 88 %raw 12 %");
  expect(region("Pipeline")).toHaveTextContent(
    "Notifications failedtried again later1",
  );
});

const zero = { error: 0, warn: 0, info: 0, debug: 0, none: 0 };

// steps is one bucket per step of so many seconds, with infos lines each.
const steps = (start: string, seconds: number, infos: number[]) =>
  infos.map((info, i) => ({
    ...zero,
    time: new Date(Date.parse(start) + i * seconds * 1000).toISOString(),
    info,
  }));

test("lines today go by the clock, not by the running step's end", async () => {
  // 14:05, the answer's last step ends at 01:00 tomorrow.
  vi.setSystemTime("2026-12-27T13:05:00Z");
  loadVolume.mockResolvedValue({
    ...volume,
    end: "2026-12-28T00:00:00Z",
    stepSeconds: 43_200,
    buckets: steps("2026-12-26T00:00:00Z", 43_200, [900, 900, 900, 600]),
    leadSteps: 1,
    hourly: {
      start: "2026-12-25T23:00:00Z",
      // 60 lines an hour, 55 in the first five minutes of this one.
      buckets: steps("2026-12-25T23:00:00Z", 3600, [
        ...Array<number>(38).fill(60),
        55,
      ]),
    },
  });
  await loaded();
  // 14 hours of 60 and the 55, against 14 hours and a twelfth of one.
  expect(tile("Lines today")).toHaveTextContent(
    "895+5.9 % vs. yesterday by 14:05",
  );
});

const linesTip = (x: number) => {
  fireEvent.pointerMove(chart("Lines over time"), { clientX: x, clientY: 100 });
  return region("Lines over time").querySelector(".tip");
};

test("the running column is drawn but in no figure", async () => {
  loadVolume.mockResolvedValue({
    ...volume,
    leadSteps: 2,
    buckets: steps(
      "2026-12-27T13:00:00Z",
      1800,
      // The last one runs from 15:30.
      [100, 100, 100, 200, 300, 5000],
    ),
  });
  await loaded();
  const section = region("Lines over time");
  expect(section).toHaveTextContent("5,600 lines · 30 min per column");
  expect(section).toHaveTextContent("peak 300 Sun 16:00");
  expect(section).toHaveTextContent("median 200");
  // Four columns: the line ends over the third.
  const line = section.querySelector("polyline.s-ink")!;
  const points = line.getAttribute("points")!.split(" ");
  expect(points).toHaveLength(3);
  expect(section.querySelector("circle")).toHaveAttribute(
    "cx",
    points[2].split(",")[0],
  );
  expect(section.querySelectorAll("clipPath")).toHaveLength(4);
  expect(linesTip(600)).toHaveTextContent(
    /lines so far5,000.*1 h average—median of all200$/,
  );
  expect(linesTip(400)).toHaveTextContent(/lines300.*1 h average250/);

  // Once the step is over it counts.
  vi.setSystemTime("2026-12-27T16:00:00Z");
  fireEvent.click(button("Reload"));
  await waitFor(() => expect(section).toHaveTextContent("peak 5,000"));
  expect(section).toHaveTextContent("median 250");
});

test("the time before the first line is no silence", async () => {
  loadVolume.mockResolvedValue({
    ...volume,
    leadSteps: 3,
    buckets: steps("2026-12-27T12:00:00Z", 1800, [0, 0, 0, 0, 100, 0, 200, 50]),
  });
  await loaded();
  const section = region("Lines over time");
  // Of 100, 0 and 200.
  expect(section).toHaveTextContent("median 100");
  expect(section.querySelectorAll("clipPath")).toHaveLength(5);
  // Five columns of about 120 from 44 on.
  expect(linesTip(60)).toHaveTextContent(/^27 Dec 14:30 – 15:00lines0/);
  expect(linesTip(60)).toHaveTextContent(/average—/);
  expect(linesTip(200)).toHaveTextContent(/lines100.*average100/);
  expect(linesTip(320)).toHaveTextContent(/lines0.*average50/);
  expect(linesTip(440)).toHaveTextContent(/lines200.*average100/);
});

test("a store that began in the running step has no figures yet", async () => {
  loadVolume.mockResolvedValue({
    ...volume,
    buckets: volume.buckets.map((b, i) => ({
      ...b,
      ...zero,
      info: i === volume.buckets.length - 1 ? 40 : 0,
    })),
    hourly: {
      ...volume.hourly,
      buckets: steps("2026-12-27T14:00:00Z", 3600, [0, 40]),
    },
  });
  await loaded();
  const section = region("Lines over time");
  expect(chart("Lines over time")).toHaveAccessibleName(/no whole column yet$/);
  expect(section).not.toHaveTextContent(/peak|median \d/);
  expect(section.querySelector("polyline")).toBeNull();
  expect(region("When logs arrive")).toHaveTextContent("No whole hour yet");
});

test("the growth per day needs most of a day", async () => {
  const points = (hours: number) => [
    { time: "2026-12-26T12:00:00Z", bytes: 1_000_000 },
    {
      time: new Date(
        Date.parse("2026-12-26T12:00:00Z") + hours * 60 * minute,
      ).toISOString(),
      bytes: 2_000_000,
    },
  ];
  loadSystem.mockResolvedValue(system({ storage: points(19) }));
  const { unmount } = await loaded();
  expect(region("Storage")).toHaveTextContent("830 MB used");
  expect(region("Storage")).not.toHaveTextContent("more per day");
  unmount();
  loadSystem.mockResolvedValue(system({ storage: points(20) }));
  await loaded();
  expect(region("Storage")).toHaveTextContent("≈ 1.2 MB more per day");
});

test("a finger's tooltip stays until a tap elsewhere or a scroll", async () => {
  await loaded();
  const section = region("Lines over time");
  const tip = () => section.querySelector(".tip");
  const drawing = chart("Lines over time");
  const touch = { pointerType: "touch", clientX: 100, clientY: 100 };
  const tap = () => {
    fireEvent.pointerDown(drawing, touch);
    fireEvent.pointerUp(drawing, touch);
    fireEvent.pointerLeave(drawing.parentElement!, touch);
  };
  tap();
  expect(tip()).not.toBeNull();
  fireEvent.pointerDown(document.body, touch);
  expect(tip()).toBeNull();
  tap();
  expect(tip()).not.toBeNull();
  fireEvent.scroll(document);
  expect(tip()).toBeNull();
  // A mouse takes it along.
  fireEvent.pointerMove(drawing, { ...touch, pointerType: "mouse" });
  expect(tip()).not.toBeNull();
  fireEvent.pointerLeave(drawing.parentElement!, { pointerType: "mouse" });
  expect(tip()).toBeNull();
});

test("the details name every host, an odd agent version stands out", async () => {
  const seen = ago(minute * 5.5);
  loadSystem.mockResolvedValue(
    system({
      agents: [
        { host: "web1", version: "0.6.0", lastSeen: seen },
        { host: "web2", version: "0.6.0", lastSeen: seen },
        { host: "nas", version: "0.5.0", lastSeen: seen },
        { host: "db1", version: "", lastSeen: null },
      ],
    }),
  );
  await loaded();
  expect(screen.getByText("nas · 0.5.0")).toHaveClass("tag-warn");
  expect(region("Versions")).toHaveTextContent("Agents 2 of 3 on 0.6.0");
  expect(screen.queryByRole("table")).toBeNull();
  fireEvent.click(button("Details"));
  const rows = within(screen.getByRole("table")).getAllByRole("row");
  expect(rows.map((r) => r.textContent)).toEqual([
    "HostAgentLast seen",
    "web10.6.05 min ago",
    "web20.6.05 min ago",
    "nas0.5.05 min ago",
    "db1—never",
  ]);
});

test("another range and a reload ask for both answers again", async () => {
  await loaded();
  expect(loadVolume).toHaveBeenLastCalledWith("24h");
  expect(loadSystem).toHaveBeenLastCalledWith("24h");
  fireEvent.click(button("30 d"));
  await waitFor(() => expect(loadVolume).toHaveBeenLastCalledWith("30d"));
  expect(loadSystem).toHaveBeenLastCalledWith("30d");
  expect(window.location.search).toBe("?range=30d");
  await screen.findByText(/averaged over the last 28 d/);
  await waitFor(() => expect(button("Reload")).toBeEnabled());
  // The Logs page knows no 30 days.
  expect(screen.getByRole("link", { name: "flow" })).toHaveAttribute(
    "href",
    "/?ownapp=flow&range=7d",
  );

  fireEvent.click(button("Reload"));
  await waitFor(() => expect(loadVolume).toHaveBeenCalledTimes(3));
  expect(loadSystem).toHaveBeenCalledTimes(3);
  // The default stays out of the URL.
  fireEvent.click(button("7 d"));
  await waitFor(() => expect(loadVolume).toHaveBeenLastCalledWith("7d"));
  expect(window.location.search).toBe("");
});

test("without the counts the hub's own figures stay", async () => {
  loadVolume.mockRejectedValueOnce(new Error("log store down"));
  render(<StatisticsPage />);
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("log store down");
  await screen.findByText("0.6.0", { selector: ".is-main" });
  // The last reading, five minutes old, names its time.
  for (const name of ["Lines stored", "Store size on disk"])
    expect(tile(name)).toHaveTextContent("as of 27.12.2026 16:45");
  expect(tile("Lines stored")).toHaveTextContent("4.8M");
  expect(tile("Lines today")).toHaveTextContent("—");
  expect(chart("Ingest delay")).toBeInTheDocument();
  expect(region("Volume by app")).toHaveTextContent("Not loaded");

  fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
  await screen.findByRole("img", { name: /^Lines over time/ });
  expect(screen.queryByRole("alert")).toBeNull();
  expect(tile("Lines stored")).not.toHaveTextContent("as of");
  expect(loadSystem).toHaveBeenCalledTimes(1);
});

test("without the hub's figures the counts stay", async () => {
  loadSystem.mockRejectedValueOnce(new Error("database is locked"));
  render(<StatisticsPage />);
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("database is locked");
  await screen.findByRole("img", { name: /^Lines over time/ });
  expect(tile("Lines today")).toHaveTextContent(/yesterday/);
  expect(tile("Lines stored")).toHaveTextContent("—");
  expect(region("Pipeline")).toHaveTextContent("Not loaded");

  fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
  await screen.findByText("0.6.0", { selector: ".is-main" });
  expect(loadVolume).toHaveBeenCalledTimes(1);
});

test("the moving line is an average or a median", async () => {
  await loaded();
  const section = within(region("Lines over time"));
  expect(section.getByText("2 h average")).toBeInTheDocument();
  fireEvent.click(button("Median"));
  expect(section.getByText("2 h median")).toBeInTheDocument();
  expect(section.queryByText("2 h average")).toBeNull();
});

test("a hidden level leaves the total", async () => {
  await loaded();
  fireEvent.click(button("no level"));
  expect(button("no level")).toHaveAttribute("aria-pressed", "false");
  expect(region("Lines over time")).toHaveTextContent(
    `${text(sumOf(drawn, false))} lines · `,
  );
  for (const name of ["error", "warn", "info", "debug"])
    fireEvent.click(button(name));
  expect(region("Lines over time")).toHaveTextContent("No level shown");
  fireEvent.click(button("no level"));
  expect(chart("Lines over time")).toBeInTheDocument();
});

test("a log store never read shows no figures, an old reading its time", async () => {
  loadSystem.mockResolvedValue(system({ logStore: null }));
  const { unmount } = render(<StatisticsPage />);
  await screen.findByText(/VictoriaLogs unknown/);
  expect(tile("Lines stored")).toHaveTextContent("Lines stored—");
  expect(tile("Store size on disk")).toHaveTextContent("Store size on disk—");
  unmount();

  loadSystem.mockResolvedValue(
    system({
      logStore: { ...systemJson.logStore, at: "2026-11-01T11:00:00Z" },
    }),
  );
  await loaded();
  expect(tile("Lines stored")).toHaveTextContent("as of 01.11.2026 12:00");
});

test("before the first samples it says since when they are collected", async () => {
  const none = { p50Ms: null, p95Ms: null, over: false };
  const empty = {
    delay: systemJson.delay.map((d) => ({ time: d.time, ...none })),
    delayTotal: none,
    storage: [],
  };
  loadSystem.mockResolvedValue(system(empty));
  const { unmount } = render(<StatisticsPage />);
  await screen.findByText("0.6.0", { selector: ".is-main" });
  for (const name of ["Ingest delay", "Storage"])
    expect(region(name)).toHaveTextContent("Collected since 28.11.2026 16:50");
  unmount();

  loadSystem.mockResolvedValue(system({ ...empty, samplesSince: null }));
  await loaded();
  for (const name of ["Ingest delay", "Storage", "Pipeline"])
    expect(region(name)).toHaveTextContent("Nothing collected yet.");
});

test("a delay beyond what the hub measures reads as at least 55 min", async () => {
  loadSystem.mockResolvedValue(
    system({ delayTotal: { p50Ms: 1600, p95Ms: 3_276_800, over: true } }),
  );
  await loaded();
  expect(region("Ingest delay")).toHaveTextContent(
    "median 1.6 s · p95 ≥ 55 min",
  );

  const delay = chart("Ingest delay");
  // The top edge has the limit's name, the scale ends below it.
  const ticks = [...delay.querySelectorAll(".c-tick")].map((t) => [
    t.textContent,
    Number(t.getAttribute("y")),
  ]);
  expect(ticks[ticks.length - 1]).toEqual(["≥ 55 min", 16]);
  expect(Math.min(...ticks.slice(0, -1).map((t) => Number(t[1])))).toBe(38);
  // One dot at the edge, no line to or from it: the p95 is in two pieces.
  const edge = [...delay.querySelectorAll(".f-muted")].filter(
    (dot) => dot.getAttribute("cy") === "12",
  );
  expect(edge).toHaveLength(1);
  const pieces = [...delay.querySelectorAll("path.s-muted")];
  expect(pieces).toHaveLength(2);
  for (const p of pieces) expect(p.getAttribute("d")).not.toContain(",12L");

  // The 13th of 48 steps, in the 800 pixels a chart has without layout.
  fireEvent.pointerMove(delay, { clientX: 238, clientY: 50 });
  expect(region("Ingest delay").querySelector(".tip")).toHaveTextContent(
    /^26 Dec( 2026)? 23:00 – 23:30p95≥ 55 minmedian1\.6 s$/,
  );
  fireEvent.pointerLeave(delay.parentElement!);
  expect(region("Ingest delay").querySelector(".tip")).toBeNull();
});

test("every chart has a tooltip", async () => {
  await loaded();
  const tipOf = (name: string, x: number, y: number) => {
    fireEvent.pointerMove(chart(name), { clientX: x, clientY: y });
    return region(name).querySelector(".tip");
  };
  const lines = tipOf("Lines over time", 48, 100)!;
  // Another year than the running one is named.
  expect(lines).toHaveTextContent(/^26 Dec( 2026)? 17:00 – 17:30lines/);
  expect(lines).toHaveTextContent(`lines${sumOf([drawn[0]])}error2`);
  // The mean of the bucket and the three before it, which are not drawn.
  expect(lines).toHaveTextContent(
    `2 h average${Math.round(sumOf(volume.buckets.slice(1, 5)) / 4)}`,
  );
  expect(tipOf("Error and warning share", 60, 50)).toHaveTextContent(
    /warn.*error.*median of both/,
  );
  expect(tipOf("When logs arrive", 40, 5)).toHaveTextContent(
    /Mon 00:00 – 01:00lines per hour\d/,
  );
  expect(tipOf("Volume by app", 200, 10)).toHaveTextContent(
    /flowlines5,219error49/,
  );
  expect(tipOf("Volume by host", 200, 60)).toHaveTextContent(/^db1lines2,062/);
  expect(tipOf("Storage", 53, 50)).toHaveTextContent(/28 Novused406 MB/);
  expect(tipOf("Patterns", 40, 50)).toHaveTextContent(/new patterns\d/);
});

test("a row leads to its lines, one without a name nowhere", async () => {
  const [host] = volume.hosts;
  loadVolume.mockResolvedValue({
    ...volume,
    hosts: [host, { ...host, host: "" }],
    apps: Array.from({ length: 11 }, (_, i) => ({
      ...volume.apps[0],
      app: `app${i}`,
    })),
  });
  await loaded();
  expect(screen.getByRole("link", { name: "web1" })).toHaveAttribute(
    "href",
    "/?host=web1&range=24h",
  );
  expect(screen.getByText("(no host)").closest("a")).toBeNull();
  const apps = within(region("Volume by app"));
  expect(apps.getAllByRole("link")).toHaveLength(8);
  expect(apps.getByText("Other (3)").closest("a")).toBeNull();
});

test("an empty range draws no charts of nothing", async () => {
  const quiet = (b: VolumeStats["buckets"][number]) => ({ ...b, ...zero });
  loadVolume.mockResolvedValue({
    ...volume,
    buckets: volume.buckets.map(quiet),
    hourly: {
      ...volume.hourly,
      buckets: volume.hourly.buckets.map(quiet),
    },
    apps: [],
    hosts: [],
  });
  render(<StatisticsPage />);
  expect(await screen.findAllByText("No lines in this range")).toHaveLength(4);
  expect(screen.getByText("No lines in the last 7 d")).toBeInTheDocument();
  expect(tile("Lines today")).toHaveTextContent("0— vs. yesterday");
});
