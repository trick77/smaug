import {
  act,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from "@testing-library/react";

import {
  getLogFacets,
  getLogHistogram,
  getLogs,
  getProblem,
  groupProblem,
  ungroupProblem,
  type LogFacets,
  type LogHistogram,
  type LogLine,
  type LogPage,
  type ProblemRef,
} from "../api/client";
import { useLoad } from "../load";
import { problemsKind } from "../problemCount";
import { optionsOf, pick as choose } from "../test/combobox";
import { LogsPage } from "./Logs";

vi.mock("../api/client", () => ({
  getLogFacets: vi.fn(),
  getLogHistogram: vi.fn(),
  getLogs: vi.fn(),
  getProblem: vi.fn(),
  groupProblem: vi.fn(),
  ungroupProblem: vi.fn(),
}));

const logs = vi.mocked(getLogs);
const facets = vi.mocked(getLogFacets);
const histogram = vi.mocked(getLogHistogram);
const lookup = vi.mocked(getProblem);
const merge = vi.mocked(groupProblem);
const ungroup = vi.mocked(ungroupProblem);

beforeEach(() => {
  lookup.mockReset();
  merge.mockReset();
  ungroup.mockReset().mockResolvedValue(undefined);
  logs.mockReset().mockResolvedValue(page([]));
  histogram.mockReset().mockResolvedValue(volume([]));
  facets.mockReset().mockResolvedValue({
    apps: ["flow", "trakk"],
    hosts: ["nas", "web1"],
    containers: ["netra"],
  });
});

afterEach(() => {
  window.history.replaceState(null, "", "/");
});

function line(msg: string, over: Partial<LogLine> = {}): LogLine {
  return {
    time: "2026-12-26T13:41:37.902123456Z",
    msg,
    level: "",
    ...over,
    fields: {
      host: "web1",
      container: "netra",
      stream: "stdout",
      format: "raw",
      ...over.fields,
    },
  };
}

function page(lines: LogLine[], over: Partial<LogPage> = {}): LogPage {
  return { lines, patterns: {}, next: null, truncated: false, ...over };
}

// A histogram of so many errors per half hour, from 25 Dec 14:00 local time.
function volume(errors: number[]): LogHistogram {
  const time = (i: number) =>
    new Date(Date.parse("2026-12-25T13:00:00Z") + i * 1_800_000).toISOString();
  return {
    start: time(0),
    end: time(errors.length),
    stepSeconds: 1800,
    buckets: errors.map((error, i) => ({
      time: time(i),
      error,
      warn: 0,
      info: 0,
      debug: 0,
      none: 0,
    })),
  };
}

function open(url = "/") {
  window.history.replaceState(null, "", url);
  render(<LogsPage />);
}

// A promise the test settles by hand.
function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (err: Error) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

const rows = () => screen.getAllByRole("button", { expanded: false });
const select = (name: string) => screen.getByRole("combobox", { name });
// facetsIn waits until the lists offer what the facets named.
const facetsIn = () =>
  waitFor(() => expect(optionsOf("App").length).toBeGreaterThan(1));
const button = (name: string) => screen.getByRole("button", { name });
// enter does what a browser does on Enter in a form with several text fields: it
// clicks the submit button, and does nothing without one or with a disabled one.
// fireEvent.submit would pass either way.
const enter = (box: HTMLElement) => {
  const send = box.closest("form")!.querySelector('[type="submit"]');
  expect(send).toBeEnabled();
  fireEvent.click(send!);
};
const url = () => new URLSearchParams(window.location.search);
const lastQuery = () => logs.mock.lastCall![0];

test("lists lines newest first, a raw one without a level", async () => {
  logs.mockResolvedValue(
    page([
      line("probe failed", {
        level: "error",
        fields: { stream: "stderr" },
      }),
      line("plain text", {
        time: "2026-12-26T12:47:02.5Z",
        fields: { host: "nas", container: "trakk-db" },
      }),
    ]),
  );
  open();
  expect(screen.getByText("Loading…")).toBeInTheDocument();
  expect(await screen.findByText("2 lines")).toBeInTheDocument();
  expect(screen.queryByText("Loading…")).toBeNull();
  expect(rows().map((r) => r.textContent)).toEqual([
    "14:41:37.902errorweb1netrastderrprobe failed",
    "13:47:02.500nastrakk-dbplain text",
  ]);
  expect(rows()[0].closest("li")).toHaveClass("lv-error");
  expect(rows()[1].closest("li")).toHaveClass("row", { exact: true });
  expect(
    screen.getByText("26 Dec 2026, 13:47:02 – 14:41:37"),
  ).toBeInTheDocument();
  expect(screen.getByRole("heading", { name: "Logs" })).toHaveClass("sr-only");
  expect(screen.queryByRole("group", { name: "Active filters" })).toBeNull();

  // The default: the last hour (and a day ahead), nothing filtered.
  const { start, end, ...rest } = lastQuery();
  expect(Date.parse(end) - Date.parse(start)).toBe(25 * 3_600_000);
  expect(rest).toEqual({
    q: "",
    app: "",
    ownapp: "",
    host: "",
    container: "",
    level: "",
    stream: "",
    fields: [],
    muted: false,
  });
  expect(facets).toHaveBeenCalledWith(start, end);
});

test("a message shows without its colour codes, its fields stay raw", async () => {
  const raw = "\x1b[31mERROR\x1b[0m fetch failed";
  logs.mockResolvedValue(page([line(raw, { fields: { note: raw } })]));
  open();
  await screen.findByText("1 line");
  const row = rows()[0];
  expect(row.querySelector(".r-msg")!.textContent).toBe("ERROR fetch failed");
  fireEvent.click(row);
  expect(document.querySelector(".full")!.textContent).toBe(
    "ERROR fetch failed",
  );
  expect(screen.getByText("note").nextElementSibling!.textContent).toContain(
    raw,
  );
});

test("the range ends a day ahead, for a browser clock behind the hosts'", async () => {
  vi.useFakeTimers({
    toFake: ["Date"],
    now: Date.parse("2026-12-26T12:00:00Z"),
  });
  try {
    logs.mockResolvedValueOnce(page([line("one")], { next: "n1" }));
    open("/?range=15m");
    const older = await screen.findByRole("button", { name: "Load older" });
    const query = {
      start: "2026-12-26T11:45:00.000Z",
      end: "2026-12-27T12:00:00.000Z",
    };
    expect(lastQuery()).toMatchObject(query);
    // Later pages read the same range.
    vi.setSystemTime(Date.parse("2026-12-26T12:05:00Z"));
    fireEvent.click(older);
    expect(logs).toHaveBeenCalledTimes(2);
    expect(lastQuery()).toMatchObject(query);
    await waitFor(() => expect(button("Refresh")).toBeEnabled());
  } finally {
    vi.useRealTimers();
  }
});

test("no + on a value too long to filter by, and none from the URL", async () => {
  logs.mockResolvedValue(
    page([
      line("one", {
        fields: {
          long: "x".repeat(2048),
          // 1024 bytes with the name, and two more.
          fits: "é".repeat(510),
          over: "é".repeat(511),
        },
      }),
    ]),
  );
  open(`/?field=long%3D${"x".repeat(2048)}&field=short%3Dx`);
  await screen.findByText("1 line");
  expect(lastQuery().fields).toEqual(["short=x"]);
  fireEvent.click(rows()[0]);
  expect(button("Filter by fits")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Filter by over" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Filter by long" })).toBeNull();
});

test("no + on a name with =, which the hub would split there", async () => {
  logs.mockResolvedValue(
    page([line("one", { fields: { "labels.a=b": "x", "labels.a": "x" } })]),
  );
  open();
  await screen.findByText("1 line");
  fireEvent.click(rows()[0]);
  expect(screen.getByText("labels.a=b")).toBeInTheDocument();
  expect(button("Filter by labels.a")).toBeInTheDocument();
  expect(
    screen.queryByRole("button", { name: "Filter by labels.a=b" }),
  ).toBeNull();
});

test("a running search does not pass off the previous answer as its own", async () => {
  const second = deferred<LogPage>();
  const third = deferred<LogPage>();
  const older = deferred<LogPage>();
  logs
    .mockResolvedValueOnce(page([]))
    .mockReturnValueOnce(second.promise)
    .mockReturnValueOnce(third.promise)
    .mockReturnValueOnce(older.promise);
  open();
  await screen.findByText("No lines match");

  choose("Level", "warn");
  expect(screen.queryByText("No lines match")).toBeNull();
  expect(screen.getByText("Loading…")).toBeInTheDocument();
  await act(async () => second.resolve(page([line("one")])));
  expect(screen.getByText("1 line")).toBeInTheDocument();
  expect(screen.queryByText("Loading…")).toBeNull();
  expect(screen.getByRole("list")).toHaveAttribute("aria-busy", "false");

  choose("Level", "error");
  expect(screen.getByText("one")).toBeInTheDocument();
  expect(screen.getByRole("list")).toHaveAttribute("aria-busy", "true");
  expect(screen.getByRole("list")).toHaveClass("stale");
  expect(screen.getByRole("status")).toHaveTextContent(/^Loading…$/);
  expect(screen.queryByText("1 line")).toBeNull();
  await act(async () =>
    third.resolve(page([line("two"), line("three")], { next: "n1" })),
  );
  expect(screen.getByText("2 lines")).toBeInTheDocument();
  expect(screen.getByRole("list")).toHaveAttribute("aria-busy", "false");

  // Older lines belong to the list that is there.
  fireEvent.click(button("Load older"));
  expect(button("Load older")).toBeDisabled();
  expect(screen.getByRole("list")).toHaveAttribute("aria-busy", "false");
  expect(screen.getByText("2 lines")).toBeInTheDocument();
  await act(async () => older.resolve(page([line("four")])));
  expect(screen.getByText("3 lines")).toBeInTheDocument();
});

test("a span over midnight says the day on every line", async () => {
  logs.mockResolvedValue(
    page([
      line("today", { time: "2026-12-26T00:10:00Z" }),
      line("yesterday", { time: "2026-12-25T22:59:59Z" }),
    ]),
  );
  open("/?range=24h");
  expect(
    await screen.findByText("25 Dec 2026, 23:59:59 – 26 Dec 2026, 01:10:00"),
  ).toBeInTheDocument();
  expect(rows()[0]).toHaveTextContent("26 Dec 01:10:00.000");
  expect(rows()[1]).toHaveTextContent("25 Dec 23:59:59.000");
});

test("highlights every search term where the hub finds it", async () => {
  logs.mockResolvedValue(
    page([
      line("I/O Timeout after timeouts, io_timeout (a+b) o"),
      line("nothing here"),
    ]),
  );
  open(`/?q=${encodeURIComponent("timeout i/o o a+b")}`);
  await screen.findByText("2 lines");
  const marks = rows().map((r) =>
    [...r.querySelectorAll("mark")].map((m) => m.textContent),
  );
  // Whole words in any case, and overlapping terms as one.
  expect(marks).toEqual([["I/O", "Timeout", "a+b", "o"], []]);
  expect(rows()[0]).toHaveTextContent(
    "I/O Timeout after timeouts, io_timeout (a+b) o",
  );
});

test("the URL's filters are searched for and shown; invalid ones are not", async () => {
  open(
    "/?q=timeout+dial&range=24h&app=flow&host=web1&container=flow&level=warn&stream=stderr" +
      "&field=labels.a%3Dx%3Dy&field=labels.a%3Dx%3Dy&field=nope&field=_time%3D1&field=a*%3D1",
  );
  expect(await screen.findByText("No lines match")).toBeInTheDocument();
  const { start, end, ...rest } = lastQuery();
  expect(Date.parse(end) - Date.parse(start)).toBe(48 * 3_600_000);
  expect(rest).toEqual({
    q: "timeout dial",
    app: "flow",
    ownapp: "",
    host: "web1",
    container: "flow",
    level: "warn",
    stream: "stderr",
    fields: ["labels.a=x=y"],
    muted: false,
  });
  expect(screen.getByRole("searchbox", { name: "Search" })).toHaveValue(
    "timeout dial",
  );
  expect(select("Time range")).toHaveValue("24h");
  expect(select("Level")).toHaveDisplayValue("Warn and above");
  const chips = within(screen.getByRole("group", { name: "Active filters" }));
  expect(
    chips
      .getAllByRole("button", { name: /^Remove filter/ })
      .map((b) => b.getAttribute("aria-label")),
  ).toEqual([
    "Remove filter contains timeout dial",
    "Remove filter app or container flow",
    "Remove filter host web1",
    "Remove filter container flow",
    "Remove filter level warn and above",
    "Remove filter stream stderr",
    "Remove filter labels.a = x=y",
  ]);
});

test("unknown values in the URL fall back to the defaults", async () => {
  open("/?range=99y&level=fatal&stream=x&what=ever");
  await screen.findByText("No lines match");
  expect(select("Time range")).toHaveValue("1h");
  expect(lastQuery()).toMatchObject({ level: "", stream: "" });
  expect(screen.queryByRole("group", { name: "Active filters" })).toBeNull();
});

test("selects apply at once, the search on Enter; back returns", async () => {
  open();
  await screen.findByText("No lines match");
  const entries = window.history.length;
  choose("Level", "error");
  expect(url().get("level")).toBe("error");
  expect(window.history.length).toBe(entries + 1);
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
  expect(lastQuery().level).toBe("error");
  choose("Time range", "7d");
  expect(url().get("range")).toBe("7d");
  choose("Time range", "1h");
  expect(url().has("range")).toBe(false);
  choose("Stream", "stderr");
  await facetsIn();
  choose("Container", "netra");
  choose("App", "trakk");
  choose("Host", "nas");
  expect(lastQuery()).toMatchObject({
    level: "error",
    stream: "stderr",
    container: "netra",
    app: "",
    ownapp: "trakk",
    host: "nas",
  });

  const calls = logs.mock.calls.length;
  const box = screen.getByRole("searchbox", { name: "Search" });
  fireEvent.change(box, { target: { value: " timeout " } });
  expect(logs).toHaveBeenCalledTimes(calls);
  enter(box);
  expect(url().get("q")).toBe("timeout");
  expect(box).toHaveValue("timeout");
  expect(logs).toHaveBeenCalledTimes(calls + 1);
  expect(lastQuery().q).toBe("timeout");
  // The same search again is a refresh, not another history entry. Enter works
  // while a search runs, too.
  const now = window.history.length;
  expect(button("Refresh")).toBeDisabled();
  enter(box);
  expect(logs).toHaveBeenCalledTimes(calls + 2);
  expect(window.history.length).toBe(now);
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
  fireEvent.click(button("Refresh"));
  expect(logs).toHaveBeenCalledTimes(calls + 3);
  expect(button("Refresh")).toBeDisabled();
  expect(button("Refresh")).toHaveClass("busy");

  act(() => {
    window.history.replaceState(null, "", "/?level=info");
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  expect(box).toHaveValue("");
  expect(select("Level")).toHaveValue("info");
  expect(lastQuery()).toMatchObject({ q: "", level: "info", host: "" });
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
});

test("emptying the field searches without the words at once", async () => {
  open("/?q=timeout&level=error");
  await screen.findByText("No lines match");
  const box = screen.getByRole("searchbox", { name: "Search" });
  const type = (value: string) => fireEvent.change(box, { target: { value } });
  const calls = logs.mock.calls.length;
  type("t");
  expect(url().get("q")).toBe("timeout");
  expect(logs).toHaveBeenCalledTimes(calls);
  type("");
  expect(box).toHaveValue("");
  expect(url().has("q")).toBe(false);
  expect(logs).toHaveBeenCalledTimes(calls + 1);
  expect(lastQuery()).toMatchObject({ q: "", level: "error" });

  // Words never searched for: the list is without them already.
  type("time");
  type("");
  expect(box).toHaveValue("");
  expect(logs).toHaveBeenCalledTimes(calls + 1);
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
});

test("the Stream select offers the host's journal", async () => {
  open();
  await screen.findByText("No lines match");
  expect(
    within(select("Stream"))
      .getAllByRole("option")
      .map((o) => o.textContent),
  ).toEqual(["All streams", "stdout", "stderr", "journal"]);
  choose("Stream", "journal");
  expect(url().get("stream")).toBe("journal");
  expect(lastQuery().stream).toBe("journal");
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
});

test("stream=journal in the URL is searched for and shown selected", async () => {
  open("/logs?stream=journal");
  await screen.findByText("No lines match");
  expect(select("Stream")).toHaveValue("journal");
  expect(lastQuery().stream).toBe("journal");
});

test("chips drop one filter, Clear all drops them all but the range", async () => {
  open("/?q=a&range=24h&host=web1&field=x%3D1&field=y%3D2");
  await screen.findByText("No lines match");
  fireEvent.click(button("Remove filter x = 1"));
  expect(url().getAll("field")).toEqual(["y=2"]);
  fireEvent.click(button("Remove filter host web1"));
  expect(url().has("host")).toBe(false);
  expect(lastQuery()).toMatchObject({ q: "a", host: "", fields: ["y=2"] });
  fireEvent.click(button("Clear all"));
  expect(window.location.search).toBe("?range=24h");
  expect(lastQuery()).toMatchObject({ q: "", fields: [] });
  expect(screen.getByRole("searchbox", { name: "Search" })).toHaveValue("");
  expect(screen.queryByRole("group", { name: "Active filters" })).toBeNull();
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
});

test("ownapp from the URL filters list and histogram until its chip goes", async () => {
  open("/?ownapp=smaug-smaug-1&level=warn");
  await screen.findByText("No lines match");
  const own = { ownapp: "smaug-smaug-1", app: "" };
  expect(lastQuery()).toMatchObject(own);
  expect(histogram.mock.lastCall![0]).toMatchObject(own);
  expect(select("App")).toHaveValue("smaug-smaug-1");
  // It outlives another filter's change.
  choose("Host", "web1");
  expect(lastQuery()).toMatchObject({ ...own, host: "web1" });
  choose("Host", "");

  fireEvent.click(button("Remove filter app smaug-smaug-1"));
  expect(window.location.search).toBe("?level=warn");
  expect(lastQuery().ownapp).toBe("");
  expect(histogram.mock.lastCall![0].ownapp).toBe("");

  act(() => {
    window.history.replaceState(null, "", "/?ownapp=smaug-smaug-1");
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  expect(lastQuery().ownapp).toBe("smaug-smaug-1");
  fireEvent.click(button("Clear all"));
  expect(window.location.search).toBe("");
  expect(lastQuery().ownapp).toBe("");
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
});

test("the App select filters by an app of the facets", async () => {
  open();
  await facetsIn();
  expect(optionsOf("App")).toEqual(["All apps", "flow", "trakk"]);
  choose("App", "trakk");
  expect(window.location.search).toBe("?ownapp=trakk");
  expect(lastQuery()).toMatchObject({ ownapp: "trakk", app: "" });
  expect(button("Remove filter app trakk")).toBeInTheDocument();
  choose("App", "");
  expect(window.location.search).toBe("");
  expect(lastQuery()).toMatchObject({ ownapp: "", app: "" });
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
});

test("an old link's app shows in the select until another choice", async () => {
  open("/?app=x");
  const old = "x (app or container)";
  await waitFor(() =>
    expect(optionsOf("App")).toEqual(["All apps", old, "flow", "trakk"]),
  );
  expect(select("App")).toHaveDisplayValue("x (app or container)");
  expect(button("Remove filter app or container x")).toBeInTheDocument();
  expect(lastQuery()).toMatchObject({ app: "x", ownapp: "" });

  // Choosing it again is no other search.
  const calls = logs.mock.calls.length;
  choose("App", old);
  expect(window.location.search).toBe("?app=x");
  expect(logs).toHaveBeenCalledTimes(calls);

  choose("App", "flow");
  expect(window.location.search).toBe("?ownapp=flow");
  expect(lastQuery()).toMatchObject({ app: "", ownapp: "flow" });
  expect(optionsOf("App")).toEqual(["All apps", "flow", "trakk"]);

  act(() => {
    window.history.replaceState(null, "", "/?app=x&ownapp=flow");
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  // Both are searched for, each has its chip.
  expect(select("App")).toHaveValue("flow");
  expect(button("Remove filter app flow")).toBeInTheDocument();
  expect(button("Remove filter app or container x")).toBeInTheDocument();
  choose("App", "");
  expect(window.location.search).toBe("");
  expect(lastQuery()).toMatchObject({ app: "", ownapp: "" });
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
});

test("a row opens to its fields; + filters by one of them", async () => {
  logs.mockResolvedValue(
    page([
      line("two\nlines", {
        level: "info",
        fields: { "labels.request_id": "r=1", "odd*": "x" },
      }),
      line("other"),
    ]),
  );
  open("/?level=info");
  await screen.findByText("2 lines");
  const [first, second] = rows();
  fireEvent.click(first);
  fireEvent.click(second);
  expect(second).toHaveAttribute("aria-expanded", "true");
  fireEvent.click(second);
  expect(second).toHaveAttribute("aria-expanded", "false");
  expect(first).toHaveAttribute("aria-expanded", "true");
  expect(screen.getAllByRole("term").map((t) => t.textContent)).toEqual([
    "container",
    "format",
    "host",
    "labels.request_id",
    "odd*",
    "stream",
  ]);
  expect(screen.getByText("r=1")).toBeInTheDocument();
  // The hub refuses such a name.
  expect(screen.queryByRole("button", { name: "Filter by odd*" })).toBeNull();

  fireEvent.click(button("Filter by labels.request_id"));
  expect(url().getAll("field")).toEqual(["labels.request_id=r=1"]);
  expect(button("Remove filter labels.request_id = r=1")).toBeInTheDocument();
  expect(lastQuery()).toMatchObject({
    level: "info",
    fields: ["labels.request_id=r=1"],
  });
  // The new search's rows are closed.
  await waitFor(() => expect(rows()[0]).not.toBe(first));
  expect(screen.queryByRole("term")).toBeNull();

  const calls = logs.mock.calls.length;
  fireEvent.click(rows()[0]);
  fireEvent.click(button("Filter by labels.request_id"));
  expect(logs).toHaveBeenCalledTimes(calls); // already filtered by it
  fireEvent.click(button("Filter by host"));
  expect(select("Host")).toHaveValue("web1");
  expect(url().get("host")).toBe("web1");
  expect(url().getAll("field")).toHaveLength(1);
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
});

test("Load older appends until the last page, an empty one", async () => {
  const next = "2026-12-26T13:41:37.902123456Z";
  logs
    .mockResolvedValueOnce(page([line("one")], { next, truncated: true }))
    .mockResolvedValueOnce(page([line("two")], { next: "n2" }))
    .mockResolvedValueOnce(page([]));
  open();
  fireEvent.click(await screen.findByRole("button", { name: "Load older" }));
  expect(button("Load older")).toBeDisabled();
  expect(await screen.findByText("2 lines")).toBeInTheDocument();
  expect(logs).toHaveBeenLastCalledWith(logs.mock.calls[0][0], next);
  // The note stands where the lines are missing.
  expect(
    screen.getAllByRole("listitem").map((l) => l.textContent),
  ).toMatchObject([
    expect.stringContaining("one"),
    "More lines share this timestamp than can be shown.",
    expect.stringContaining("two"),
  ]);
  fireEvent.click(button("Load older"));
  await waitFor(() =>
    expect(screen.queryByRole("button", { name: "Load older" })).toBeNull(),
  );
  expect(logs).toHaveBeenLastCalledWith(logs.mock.calls[0][0], "n2");
  expect(screen.getByText("2 lines")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("a failed search keeps the last list and can be retried", async () => {
  logs
    .mockRejectedValueOnce(new Error("log store unavailable"))
    .mockResolvedValueOnce(page([line("one")], { next: "n1" }))
    .mockRejectedValueOnce(new Error("log store unavailable"))
    .mockResolvedValueOnce(page([line("two"), line("three")]));
  open();
  expect(await screen.findByRole("alert")).toHaveTextContent(
    /Could not load: log store unavailable$|unavailableRetry$/,
  );
  expect(screen.queryByText("No lines match")).toBeNull();
  fireEvent.click(button("Retry"));
  expect(await screen.findByText("1 line")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();

  choose("Level", "warn");
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "Showing the last data.",
  );
  expect(screen.getByText("one")).toBeInTheDocument();
  // It would continue a search that is no longer the one asked for.
  expect(button("Load older")).toBeDisabled();
  fireEvent.click(button("Retry"));
  expect(await screen.findByText("2 lines")).toBeInTheDocument();
  expect(lastQuery().level).toBe("warn");
  expect(screen.queryByRole("alert")).toBeNull();
});

test("a failed Load older keeps the list and the button", async () => {
  logs
    .mockResolvedValueOnce(page([line("one")], { next: "n1" }))
    .mockRejectedValueOnce(new Error("log store unavailable"))
    .mockResolvedValueOnce(page([line("two")]));
  open();
  fireEvent.click(await screen.findByRole("button", { name: "Load older" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("unavailable");
  expect(screen.getByText("one")).toBeInTheDocument();
  expect(button("Load older")).toBeEnabled();
  fireEvent.click(button("Retry"));
  expect(await screen.findByText("2 lines")).toBeInTheDocument();
  expect(logs).toHaveBeenLastCalledWith(logs.mock.calls[0][0], "n1");
  expect(screen.queryByRole("alert")).toBeNull();
});

test("the facets fill the selects; a selected value stays", async () => {
  open("/?host=gone");
  await facetsIn();
  expect(optionsOf("Host")).toEqual(["All hosts", "gone", "nas", "web1"]);
  expect(select("Host")).toHaveValue("gone");
  expect(optionsOf("Container")).toEqual(["All containers", "netra"]);
  expect(optionsOf("App")).toEqual(["All apps", "flow", "trakk"]);

  // Failed facets leave the options and the list alone.
  facets.mockRejectedValue(new Error("log store unavailable"));
  logs.mockResolvedValue(page([line("one")]));
  choose("Time range", "24h");
  expect(await screen.findByText("1 line")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(optionsOf("Host")).toEqual(["All hosts", "gone", "nas", "web1"]);
});

test("the facets are asked for again with the range or Refresh only", async () => {
  const late = deferred<LogFacets>();
  facets.mockReturnValueOnce(late.promise);
  open();
  await screen.findByText("No lines match");
  choose("Level", "warn");
  expect(facets).toHaveBeenCalledTimes(1);

  choose("Time range", "24h");
  expect(facets).toHaveBeenCalledTimes(2);
  await facetsIn();
  await act(async () =>
    late.resolve({ apps: [], hosts: ["old"], containers: [] }),
  );
  expect(optionsOf("Host")).toEqual(["All hosts", "nas", "web1"]);

  // The app names took too long: the known ones stay.
  facets.mockResolvedValueOnce({ apps: null, hosts: ["new"], containers: [] });
  fireEvent.click(button("Refresh"));
  await waitFor(() => expect(optionsOf("Host")).toEqual(["All hosts", "new"]));
  expect(optionsOf("App")).toContain("trakk");

  // A failed request is made up for by the next search.
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
  facets.mockRejectedValueOnce(new Error("log store unavailable"));
  fireEvent.click(button("Refresh"));
  expect(facets).toHaveBeenCalledTimes(4);
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
  choose("Level", "error");
  expect(facets).toHaveBeenCalledTimes(5);
});

test("a late Load older appends nothing to the next search", async () => {
  const older = deferred<LogPage>();
  const second = deferred<LogPage>();
  logs
    .mockResolvedValueOnce(page([line("one")], { next: "n1" }))
    .mockReturnValueOnce(older.promise)
    .mockReturnValueOnce(second.promise);
  open();
  fireEvent.click(await screen.findByRole("button", { name: "Load older" }));
  choose("Level", "warn");
  await act(async () => older.resolve(page([line("late")], { next: "n2" })));
  expect(screen.getByText("one")).toBeInTheDocument();
  expect(screen.queryByText("late")).toBeNull();
  await act(async () => second.resolve(page([line("two")], { next: "n3" })));
  expect(screen.getByText("two")).toBeInTheDocument();
  expect(screen.queryByText("one")).toBeNull();
  expect(screen.queryByText("late")).toBeNull();
  expect(button("Load older")).toBeEnabled();
});

test("the histogram takes the filters and ends now, on Refresh too", async () => {
  histogram.mockResolvedValue(volume([3, 0, 4]));
  const before = Date.now();
  open("/?q=dial&range=24h&host=web1&field=x%3D1&muted=hide");
  expect(await screen.findByText("7 lines")).toBeInTheDocument();
  expect(screen.getByText(/30 min per bar/)).toBeInTheDocument();
  const { start, end, ...rest } = histogram.mock.lastCall![0];
  expect(rest).toMatchObject({
    q: "dial",
    host: "web1",
    level: "",
    fields: ["x=1"],
    muted: true,
  });
  expect(start).toBe(lastQuery().start);
  expect(Date.parse(end)).toBeGreaterThanOrEqual(before);
  expect(Date.parse(end)).toBeLessThanOrEqual(Date.now());
  expect(Date.parse(end) - Date.parse(start)).toBe(24 * 3_600_000);

  await waitFor(() => expect(button("Refresh")).toBeEnabled());
  // The last one stays while the next one loads.
  const next = deferred<LogHistogram>();
  histogram.mockReturnValueOnce(next.promise);
  fireEvent.click(button("Refresh"));
  expect(histogram).toHaveBeenCalledTimes(2);
  expect(screen.getByRole("region", { name: "Volume" })).toHaveAttribute(
    "aria-busy",
    "true",
  );
  expect(screen.getByText("7 lines")).toBeInTheDocument();
  await act(async () => next.resolve(volume([9])));
  expect(screen.getByText("9 lines")).toBeInTheDocument();
  expect(screen.getByRole("region", { name: "Volume" })).toHaveAttribute(
    "aria-busy",
    "false",
  );
});

test("a bar sets a fixed range in the URL, the chip removes it", async () => {
  vi.useFakeTimers({
    toFake: ["Date"],
    now: Date.parse("2026-12-26T12:00:00Z"),
  });
  try {
    logs.mockResolvedValue(page([line("one")], { next: "n1" }));
    histogram.mockResolvedValue(volume([3, 0, 4]));
    open("/?range=24h&level=warn");
    const entries = window.history.length;
    fireEvent.click(
      await screen.findByRole("button", { name: /^25 Dec 15:00 to 15:30/ }),
    );
    const fixed = {
      start: "2026-12-25T14:00:00.000Z",
      end: "2026-12-25T14:30:00.000Z",
    };
    expect(Object.fromEntries(url())).toEqual({
      range: "24h",
      level: "warn",
      ...fixed,
    });
    expect(window.history.length).toBe(entries + 1);
    expect(lastQuery()).toMatchObject({ level: "warn", ...fixed });
    expect(histogram.mock.lastCall![0]).toMatchObject(fixed);
    expect(facets).toHaveBeenLastCalledWith(fixed.start, fixed.end);
    expect(select("Time range")).toHaveDisplayValue("Fixed range");
    await waitFor(() => expect(button("Load older")).toBeEnabled());
    fireEvent.click(button("Load older"));
    expect(logs.mock.lastCall![1]).toBe("n1");
    expect(lastQuery()).toMatchObject(fixed);

    fireEvent.click(button("Remove filter time 25 Dec 15:00 – 15:30"));
    expect(window.location.search).toBe("?level=warn&range=24h");
    expect(select("Time range")).toHaveValue("24h");
    expect(lastQuery().start).toBe("2026-12-25T12:00:00.000Z");
    await waitFor(() => expect(button("Refresh")).toBeEnabled());
  } finally {
    vi.useRealTimers();
  }
});

test("a preset and Clear all end a fixed range", async () => {
  const fixed = "start=2026-12-25T14:00:00Z&end=2026-12-25T15:00:00Z";
  open(`/?${fixed}`);
  await screen.findByText("No lines match");
  // The preset that stood there before, too.
  choose("Time range", "1h");
  expect(window.location.search).toBe("");
  expect(select("Time range")).toHaveValue("1h");
  choose("Level", "warn");
  act(() => {
    window.history.replaceState(null, "", `/?range=7d&${fixed}`);
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  expect(lastQuery().start).toBe("2026-12-25T14:00:00.000Z");
  fireEvent.click(button("Clear all"));
  expect(window.location.search).toBe("?range=7d");
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
});

test.each([
  "start=2026-12-25T14:00:00Z",
  "start=2026-12-25T14:00:00Z&end=soon",
  "start=2026-12-25T14:00:00Z&end=2026-12-25T14:00:00Z",
  "start=2026-12-25T15:00:00Z&end=2026-12-25T14:00:00Z",
])("a broken fixed range is ignored: %s", async (query) => {
  open(`/?${query}`);
  await screen.findByText("No lines match");
  const { start, end } = lastQuery();
  expect(Date.parse(end) - Date.parse(start)).toBe(25 * 3_600_000);
  expect(select("Time range")).toHaveValue("1h");
  expect(screen.queryByRole("group", { name: "Active filters" })).toBeNull();
});

test("a failed histogram leaves the list; the next search brings one", async () => {
  histogram.mockRejectedValueOnce(new Error("log store unavailable"));
  logs.mockResolvedValue(page([line("one")]));
  open();
  expect(
    await screen.findByText("The histogram could not be loaded."),
  ).toBeInTheDocument();
  expect(await screen.findByText("1 line")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
  histogram.mockResolvedValue(volume([8]));
  choose("Level", "error");
  expect(await screen.findByText("8 lines")).toBeInTheDocument();
  expect(screen.queryByText("The histogram could not be loaded.")).toBeNull();
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
});

test("late histograms of an earlier search are dropped", async () => {
  const first = deferred<LogHistogram>();
  const failing = deferred<LogHistogram>();
  histogram
    .mockReturnValueOnce(first.promise)
    .mockReturnValueOnce(failing.promise)
    .mockResolvedValueOnce(volume([5]));
  open();
  choose("Level", "warn");
  choose("Level", "error");
  expect(await screen.findByText("5 lines")).toBeInTheDocument();
  await act(async () => {
    first.resolve(volume([6]));
    failing.reject(new Error("too late"));
  });
  expect(screen.getByText("5 lines")).toBeInTheDocument();
  expect(screen.queryByText("6 lines")).toBeNull();
  expect(screen.queryByText("The histogram could not be loaded.")).toBeNull();
});

test("late answers of an earlier search are dropped", async () => {
  const first = deferred<LogPage>();
  const failing = deferred<LogPage>();
  logs
    .mockReturnValueOnce(first.promise)
    .mockReturnValueOnce(failing.promise)
    .mockResolvedValueOnce(page([line("current")]));
  open();
  choose("Level", "warn");
  choose("Level", "error");
  expect(await screen.findByText("current")).toBeInTheDocument();
  await facetsIn();
  await act(async () => {
    first.resolve(page([line("late"), line("later")], { next: "n1" }));
    failing.reject(new Error("too late"));
  });
  expect(screen.getByText("1 line")).toBeInTheDocument();
  expect(screen.getByText("current")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByRole("button", { name: "Load older" })).toBeNull();
});

test("a line's pattern reads as its template and filters by its id", async () => {
  logs.mockResolvedValue(
    page([line("dial a", { fields: { pattern: "p1" } })], {
      patterns: { p1: "dial <*> failed" },
    }),
  );
  open();
  await screen.findByText("1 line");
  fireEvent.click(rows()[0]);
  const value = screen.getByText("pattern").nextElementSibling!;
  expect(value).toHaveTextContent("dial <*> failed");
  expect(within(value as HTMLElement).getByText("<*>")).toHaveClass("ph");
  expect(screen.queryByText("p1")).toBeNull();

  fireEvent.click(button("Filter by pattern"));
  expect(url().getAll("field")).toEqual(["pattern=p1"]);
  expect(lastQuery().fields).toEqual(["pattern=p1"]);
  // The template is known from the line, before the new search answers.
  expect(button("Remove filter pattern = dial <*> failed")).toBeInTheDocument();
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
});

test("a pattern's chip says the id until the template is known", async () => {
  const first = deferred<LogPage>();
  logs.mockReturnValueOnce(first.promise);
  // Two of the same template (another app's), and an id every object has.
  open("/?field=pattern%3Dp1&field=pattern%3Dp2&field=pattern%3Dconstructor");
  expect(button("Remove filter pattern = p1")).toBeInTheDocument();
  await act(async () =>
    first.resolve(page([], { patterns: { p1: "dial <*>", p2: "dial <*>" } })),
  );
  const chips = screen.getAllByRole("button", {
    name: "Remove filter pattern = dial <*>",
  });
  expect(chips).toHaveLength(2);
  expect(button("Remove filter pattern = constructor")).toBeInTheDocument();
  expect(url().getAll("field")).toContain("pattern=p1");
  fireEvent.click(chips[1]);
  expect(url().getAll("field")).toEqual(["pattern=p1", "pattern=constructor"]);
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
});

test("older pages add their templates to the known ones", async () => {
  logs
    .mockResolvedValueOnce(
      page([line("one", { fields: { pattern: "p1" } })], {
        next: "n1",
        patterns: { p1: "first <*>" },
      }),
    )
    .mockResolvedValueOnce(
      page(
        [
          line("two", { fields: { pattern: "p2" } }),
          line("three", { fields: { pattern: "p3" } }),
        ],
        { patterns: { p2: "second <*>" } },
      ),
    );
  open();
  fireEvent.click(await screen.findByRole("button", { name: "Load older" }));
  await screen.findByText("3 lines");
  for (const row of rows()) fireEvent.click(row);
  expect(
    screen
      .getAllByText("pattern")
      .map((dt) => dt.nextElementSibling!.firstElementChild!.textContent),
  ).toEqual(["first <*>", "second <*>", "p3"]);
});

describe("Group similar…", () => {
  beforeEach(() => {
    // jsdom has the element, but neither of these.
    HTMLDialogElement.prototype.showModal = function () {
      this.open = true;
    };
    HTMLDialogElement.prototype.close = function () {
      this.open = false;
    };
    logs.mockResolvedValue(
      page([
        line("login of amy failed", { fields: { pattern: "p1" } }),
        line("login of bob failed", { fields: { pattern: "p2" } }),
      ]),
    );
  });
  afterEach(() => {
    const proto = HTMLDialogElement.prototype as Partial<HTMLDialogElement>;
    delete proto.showModal;
    delete proto.close;
  });

  const ref = (over: Partial<ProblemRef> = {}): ProblemRef => ({
    id: "p1",
    state: "new",
    app: "netra",
    level: "error",
    template: "login of amy failed",
    cut: false,
    group: false,
    groupable: true,
    ...over,
  });
  // The first row, open.
  const openRow = async () => {
    open();
    await screen.findByText("2 lines");
    fireEvent.click(rows()[0]);
  };
  const similar = () => button("Group similar…");
  // Picks a word in the open dialog and groups by it.
  const groupBy = async (word: string) => {
    merge.mockResolvedValue({
      id: "g",
      template: "login of <*> failed",
      members: 2,
      state: "new",
    });
    const dialog = within(await screen.findByRole("dialog"));
    fireEvent.click(dialog.getByRole("button", { name: word }));
    await dialog.findByText("Matches 2 problems of netra");
    fireEvent.click(dialog.getByRole("button", { name: "Group" }));
  };

  test("is only on a line with a pattern", async () => {
    logs.mockResolvedValue(page([line("one")]));
    open();
    await screen.findByText("1 line");
    fireEvent.click(rows()[0]);
    expect(button("Filter by host")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Group similar…" })).toBeNull();
  });

  test("grouping and its Undo leave the Overview no last answer from before", async () => {
    const load = async () => "problems";
    // What the Overview would begin with.
    const kept = () => {
      const { result, unmount } = renderHook(() =>
        useLoad(load, 0, problemsKind),
      );
      const { data } = result.current;
      unmount();
      return data;
    };
    const visit = async () => {
      const { result, unmount } = renderHook(() =>
        useLoad(load, 0, problemsKind),
      );
      await waitFor(() => expect(result.current.loading).toBe(false));
      unmount();
    };
    await visit();
    expect(kept()).toBe("problems");
    lookup.mockResolvedValue(ref());
    await openRow();
    fireEvent.click(similar());
    await groupBy("amy");
    await screen.findByText("Grouped 2 problems.");
    expect(kept()).toBeUndefined();

    await visit();
    fireEvent.click(button("Undo"));
    await waitFor(() =>
      expect(screen.queryByText("Grouped 2 problems.")).toBeNull(),
    );
    expect(kept()).toBeUndefined();
  });

  test("groups the line's problem, Undo ends the new group", async () => {
    const changed = vi.fn();
    window.addEventListener("app:problems", changed);
    const answer = deferred<ProblemRef>();
    lookup.mockReturnValueOnce(answer.promise);
    await openRow();
    similar().focus();
    fireEvent.click(similar());
    expect(lookup).toHaveBeenCalledExactlyOnceWith("p1");
    expect(similar()).toBeDisabled();
    expect(screen.queryByRole("dialog")).toBeNull();
    await act(async () => answer.resolve(ref()));
    expect(similar()).toBeEnabled();

    await groupBy("amy");
    expect(await screen.findByText("Grouped 2 problems.")).toBeInTheDocument();
    expect(merge).toHaveBeenLastCalledWith("p1", [2], false);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(changed).toHaveBeenCalledTimes(1);
    // The list is not read again.
    expect(logs).toHaveBeenCalledTimes(1);

    fireEvent.click(button("Undo"));
    expect(ungroup).toHaveBeenCalledExactlyOnceWith("g");
    await waitFor(() =>
      expect(screen.queryByText("Grouped 2 problems.")).toBeNull(),
    );
    expect(changed).toHaveBeenCalledTimes(2);
    window.removeEventListener("app:problems", changed);
  });

  test("a member's line shows its group, widened without Undo", async () => {
    lookup.mockResolvedValue(
      ref({ id: "g0", group: true, template: "login of <*> failed" }),
    );
    await openRow();
    fireEvent.click(similar());
    const words = within(await screen.findByRole("dialog")).getByRole("group", {
      name: "Words of the message",
    });
    expect(words).toHaveTextContent(/^loginof<\*>failed$/);
    await groupBy("failed");
    expect(await screen.findByText("Grouped 2 problems.")).toBeInTheDocument();
    expect(merge).toHaveBeenLastCalledWith("g0", [3], false);
    expect(screen.queryByRole("button", { name: "Undo" })).toBeNull();
  });

  test("Cancel closes the dialog, the focus is on the button", async () => {
    lookup.mockResolvedValue(ref());
    await openRow();
    fireEvent.click(similar());
    await screen.findByRole("dialog");
    expect(similar()).toHaveFocus();
    fireEvent.click(button("Cancel"));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(merge).not.toHaveBeenCalled();
  });

  test("lines with nothing in common get a note, no dialog", async () => {
    lookup.mockResolvedValue(ref({ groupable: false }));
    await openRow();
    fireEvent.click(similar());
    expect(
      await screen.findByText(
        "These lines have nothing in common: this app logs more different messages than Smaug tells apart.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(similar()).toBeEnabled();
  });

  test("a done problem gets a note, no dialog", async () => {
    lookup.mockResolvedValue(ref({ state: "done" }));
    await openRow();
    fireEvent.click(similar());
    expect(
      await screen.findByText(
        "This problem is done. Grouping would mark the similar ones done too: decide on it on the Overview first.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(merge).not.toHaveBeenCalled();
    expect(similar()).toBeEnabled();
  });

  test("a failed lookup says why and can be tried again", async () => {
    lookup.mockRejectedValueOnce(new Error("no such problem"));
    await openRow();
    fireEvent.click(similar());
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /^no such problem$/,
    );
    expect(screen.queryByRole("dialog")).toBeNull();
    lookup.mockResolvedValueOnce(ref());
    fireEvent.click(similar());
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  test("a late answer for a row that is gone opens nothing", async () => {
    const late = deferred<ProblemRef>();
    lookup.mockReturnValueOnce(late.promise);
    await openRow();
    fireEvent.click(similar());
    logs.mockResolvedValue(page([line("other")]));
    choose("Level", "error");
    await screen.findByText("1 line");
    await act(async () => late.resolve(ref()));
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  test("another row's late answer leaves the open dialog alone", async () => {
    const late = deferred<ProblemRef>();
    lookup.mockReturnValueOnce(late.promise).mockResolvedValueOnce(ref());
    await openRow();
    fireEvent.click(similar());
    fireEvent.click(rows()[0]);
    fireEvent.click(
      screen.getAllByRole("button", { name: "Group similar…" })[1],
    );
    expect(await screen.findByRole("dialog")).toHaveTextContent("amy");
    await act(async () =>
      late.resolve(ref({ id: "p2", template: "login of bob failed" })),
    );
    expect(screen.getByRole("dialog")).toHaveTextContent("amy");
  });
});

test("Hide ignored problems is part of the search and of the URL", async () => {
  open("/?level=error");
  await screen.findByText("No lines match");
  const toggle = screen.getByRole("switch", { name: "Hide ignored problems" });
  expect(toggle).not.toBeChecked();
  expect(lastQuery().muted).toBe(false);

  logs.mockResolvedValueOnce(page([line("one")], { next: "n1" }));
  fireEvent.click(toggle);
  expect(toggle).toBeChecked();
  expect(window.location.search).toBe("?level=error&muted=hide");
  expect(lastQuery()).toMatchObject({ level: "error", muted: true });
  fireEvent.click(await screen.findByRole("button", { name: "Load older" }));
  expect(lastQuery().muted).toBe(true);
  await waitFor(() => expect(button("Refresh")).toBeEnabled());

  fireEvent.click(toggle);
  expect(window.location.search).toBe("?level=error");
  expect(lastQuery().muted).toBe(false);
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
});
