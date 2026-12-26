import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";

import {
  getLogFacets,
  getLogs,
  type LogFacets,
  type LogLine,
  type LogPage,
} from "../api/client";
import { LogsPage } from "./Logs";

vi.mock("../api/client", () => ({ getLogFacets: vi.fn(), getLogs: vi.fn() }));

const logs = vi.mocked(getLogs);
const facets = vi.mocked(getLogFacets);

beforeEach(() => {
  logs.mockReset().mockResolvedValue(page([]));
  facets
    .mockReset()
    .mockResolvedValue({ hosts: ["nas", "web1"], containers: ["netra"] });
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
  return { lines, next: null, truncated: false, ...over };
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
const choose = (name: string, value: string) =>
  fireEvent.change(select(name), { target: { value } });
const button = (name: string) => screen.getByRole("button", { name });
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

  // The default: the last hour, nothing filtered.
  const { start, end, ...rest } = lastQuery();
  expect(Date.parse(end) - Date.parse(start)).toBe(3_600_000);
  expect(rest).toEqual({
    q: "",
    host: "",
    container: "",
    level: "",
    stream: "",
    fields: [],
  });
  expect(facets).toHaveBeenCalledWith(start, end);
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
    "/?q=timeout+dial&range=24h&host=web1&container=flow&level=warn&stream=stderr" +
      "&field=labels.a%3Dx%3Dy&field=labels.a%3Dx%3Dy&field=nope&field=_time%3D1&field=a*%3D1",
  );
  expect(await screen.findByText("No lines match")).toBeInTheDocument();
  const { start, end, ...rest } = lastQuery();
  expect(Date.parse(end) - Date.parse(start)).toBe(24 * 3_600_000);
  expect(rest).toEqual({
    q: "timeout dial",
    host: "web1",
    container: "flow",
    level: "warn",
    stream: "stderr",
    fields: ["labels.a=x=y"],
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

test("selects apply at once, the search on submit; back returns", async () => {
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
  await screen.findByRole("option", { name: "netra" });
  choose("Container", "netra");
  choose("Host", "nas");
  expect(lastQuery()).toMatchObject({
    level: "error",
    stream: "stderr",
    container: "netra",
    host: "nas",
  });

  const calls = logs.mock.calls.length;
  const box = screen.getByRole("searchbox", { name: "Search" });
  fireEvent.change(box, { target: { value: " timeout " } });
  expect(logs).toHaveBeenCalledTimes(calls);
  fireEvent.submit(box);
  expect(url().get("q")).toBe("timeout");
  expect(box).toHaveValue("timeout");
  expect(logs).toHaveBeenCalledTimes(calls + 1);
  expect(lastQuery().q).toBe("timeout");
  // The same search again is a refresh, not another history entry.
  const now = window.history.length;
  fireEvent.submit(box);
  expect(logs).toHaveBeenCalledTimes(calls + 2);
  expect(window.history.length).toBe(now);
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
  fireEvent.click(button("Refresh"));
  expect(logs).toHaveBeenCalledTimes(calls + 3);
  expect(button("Refresh")).toBeDisabled();

  act(() => {
    window.history.replaceState(null, "", "/?level=info");
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  expect(box).toHaveValue("");
  expect(select("Level")).toHaveValue("info");
  expect(lastQuery()).toMatchObject({ q: "", level: "info", host: "" });
  await waitFor(() => expect(button("Refresh")).toBeEnabled());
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
  await screen.findByRole("option", { name: "nas" });
  const options = (name: string) =>
    within(select(name))
      .getAllByRole("option")
      .map((o) => o.textContent);
  expect(options("Host")).toEqual(["All hosts", "gone", "nas", "web1"]);
  expect(select("Host")).toHaveValue("gone");
  expect(options("Container")).toEqual(["All containers", "netra"]);

  // Failed facets leave the options and the list alone.
  facets.mockRejectedValue(new Error("log store unavailable"));
  logs.mockResolvedValue(page([line("one")]));
  choose("Time range", "24h");
  expect(await screen.findByText("1 line")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(options("Host")).toEqual(["All hosts", "gone", "nas", "web1"]);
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
  expect(screen.getByText("1 line")).toBeInTheDocument();
  await act(async () => second.resolve(page([line("two")], { next: "n3" })));
  expect(screen.getByText("two")).toBeInTheDocument();
  expect(screen.queryByText("one")).toBeNull();
  expect(screen.queryByText("late")).toBeNull();
  expect(button("Load older")).toBeEnabled();
});

test("late answers of an earlier search are dropped", async () => {
  const first = deferred<LogPage>();
  const failing = deferred<LogPage>();
  const firstFacets = deferred<LogFacets>();
  logs
    .mockReturnValueOnce(first.promise)
    .mockReturnValueOnce(failing.promise)
    .mockResolvedValueOnce(page([line("current")]));
  facets.mockReturnValueOnce(firstFacets.promise);
  open();
  choose("Level", "warn");
  choose("Level", "error");
  expect(await screen.findByText("current")).toBeInTheDocument();
  await screen.findByRole("option", { name: "nas" });
  await act(async () => {
    first.resolve(page([line("late"), line("later")], { next: "n1" }));
    failing.reject(new Error("too late"));
    firstFacets.resolve({ hosts: ["old"], containers: [] });
  });
  expect(screen.getByText("1 line")).toBeInTheDocument();
  expect(screen.getByText("current")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByRole("option", { name: "old" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Load older" })).toBeNull();
});
