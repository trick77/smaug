import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";

import {
  ApiError,
  getLogFacets,
  getLogs,
  getPatterns,
  mutePattern,
  unmutePattern,
  type LogLine,
  type LogPage,
  type Pattern,
  type PatternList,
} from "../api/client";
import { PatternsPage } from "./Patterns";

vi.mock("../api/client", async (original) => ({
  ...(await original<typeof import("../api/client")>()),
  getLogFacets: vi.fn(),
  getLogs: vi.fn(),
  getPatterns: vi.fn(),
  mutePattern: vi.fn(),
  unmutePattern: vi.fn(),
}));

const list = vi.mocked(getPatterns);
const logs = vi.mocked(getLogs);
const facets = vi.mocked(getLogFacets);
const mute = vi.mocked(mutePattern);
const unmute = vi.mocked(unmutePattern);

beforeEach(() => {
  list.mockReset().mockResolvedValue(answer([]));
  logs.mockReset().mockResolvedValue(page([]));
  facets
    .mockReset()
    .mockResolvedValue({ apps: ["flow", "trakk"], hosts: [], containers: [] });
  mute.mockReset().mockResolvedValue(undefined);
  unmute.mockReset().mockResolvedValue(undefined);
});

afterEach(() => {
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

const minute = 60_000;
const ago = (ms: number) => new Date(Date.now() - ms).toISOString();

function pattern(over: Partial<Pattern> = {}): Pattern {
  return {
    id: "p1",
    app: "flow",
    raw: false,
    level: "warn",
    template: "dial <*> failed",
    firstSeen: ago(50 * 60 * minute),
    lastSeen: ago(5.5 * minute),
    count: 1,
    new: false,
    muted: false,
    hits: Array<number>(24).fill(0),
    ...over,
  };
}

const answer = (
  patterns: Pattern[],
  over: Partial<PatternList> = {},
): PatternList => ({ patterns, truncated: false, ...over });

const page = (lines: LogLine[]): LogPage => ({
  lines,
  patterns: {},
  next: null,
  truncated: false,
});

function line(msg: string): LogLine {
  return {
    time: "2026-12-26T13:41:37.902123456Z",
    msg,
    level: "warn",
    fields: { host: "web1", container: "netra", pattern: "p1" },
  };
}

function open(url = "/patterns") {
  window.history.replaceState(null, "", url);
  render(<PatternsPage />);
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

const button = (name: string) => screen.getByRole("button", { name });
const select = (name: string) => screen.getByRole("combobox", { name });
const radio = (name: string) => screen.getByRole("radio", { name });
const choose = (name: string, value: string) =>
  fireEvent.change(select(name), { target: { value } });
const url = () => window.location.search;
const lastQuery = () => list.mock.lastCall![0];
const rows = () =>
  screen.getAllByRole("button").filter((b) => b.hasAttribute("aria-expanded"));
const settled = () => waitFor(() => expect(button("Refresh")).toBeEnabled());

test("asks for warn and above of the last 24 hours, up to now", async () => {
  open();
  expect(screen.getByText("Loading…")).toBeInTheDocument();
  expect(await screen.findByText("No patterns match")).toBeInTheDocument();
  const { start, end, ...rest } = lastQuery();
  expect(rest).toEqual({ app: "", level: "warn", show: "all" });
  expect(Date.parse(end) - Date.parse(start)).toBe(24 * 60 * minute);
  expect(Date.parse(end)).toBeLessThanOrEqual(Date.now());
  expect(select("Level")).toHaveDisplayValue("Warn and above");
  expect(select("Time range")).toHaveDisplayValue("Last 24 hours");
  expect(radio("All")).toBeChecked();
  expect(screen.getByRole("heading", { name: "Patterns" })).toHaveClass(
    "sr-only",
  );
  expect(document.title).toMatch(/Patterns$/);
});

test("the filters go into the URL, a default one does not", async () => {
  open();
  await screen.findByRole("option", { name: "trakk" });
  await settled();
  choose("App", "trakk");
  expect(url()).toBe("?app=trakk");
  choose("Level", "");
  expect(url()).toBe("?app=trakk&level=all");
  expect(lastQuery().level).toBe("");
  choose("Time range", "1h");
  fireEvent.click(radio("New"));
  expect(url()).toBe("?app=trakk&level=all&range=1h&show=new");
  const { start, end, ...rest } = lastQuery();
  expect(rest).toEqual({ app: "trakk", level: "", show: "new" });
  expect(Date.parse(end) - Date.parse(start)).toBe(60 * minute);
  choose("App", "");
  choose("Level", "warn");
  choose("Time range", "24h");
  fireEvent.click(radio("All"));
  expect(url()).toBe("");
  await settled();
});

test("the filters are read from the URL, unknown values ignored", async () => {
  open("/patterns?app=gone&level=error&range=7d&show=muted");
  await screen.findByText("No patterns match");
  expect(lastQuery()).toMatchObject({
    app: "gone",
    level: "error",
    show: "muted",
  });
  expect(select("App")).toHaveValue("gone");
  expect(select("Time range")).toHaveValue("7d");
  expect(radio("Muted")).toBeChecked();
  act(() => {
    window.history.replaceState(null, "", "/patterns?level=x&range=y&show=z");
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  expect(lastQuery()).toMatchObject({ app: "", level: "warn", show: "all" });
  expect(select("Time range")).toHaveValue("24h");
  await settled();
});

test("lists the patterns in the hub's order", async () => {
  list.mockResolvedValue(
    answer([
      pattern({
        id: "a",
        level: "error",
        template: "dial <*> failed after <*>",
        new: true,
        count: 12,
        hits: [...Array<number>(22).fill(0), 4, 8],
      }),
      pattern({
        id: "b",
        app: "netra-db",
        raw: true,
        level: "",
        template: "(more than 2,000 patterns, not told apart)",
        count: 1_234_567,
      }),
      pattern({
        id: "c",
        level: "info",
        template: "gone",
        muted: true,
        lastSeen: null,
        count: 0,
      }),
    ]),
  );
  open();
  expect(await screen.findByText("3 patterns")).toBeInTheDocument();
  expect(screen.getByText(/1 new/)).toHaveTextContent("1 new · 1 muted");
  expect(rows().map((r) => r.textContent)).toEqual([
    "errorflownewdial <*> failed after <*>122 days ago5 min ago",
    "nonenetra-dbraw(more than 2,000 patterns, not told apart)1,234,5672 days ago5 min ago",
    "infoflowmutedgone02 days ago–",
  ]);
  const [a, b, c] = rows();
  expect(within(a).getAllByText("<*>")[0]).toHaveClass("ph");
  expect(a.closest("li")).toHaveClass("lv-error");
  expect(a.querySelector(".dot")).toHaveClass("dot-bad");
  expect(b.querySelector(".dot")).toHaveClass("dot", { exact: true });
  expect(within(b).getByText("netra-db")).toHaveClass("p-raw");
  expect(b.closest("li")).not.toHaveClass("is-muted");
  expect(c.closest("li")).toHaveClass("is-muted");

  const points = (row: HTMLElement) =>
    row.querySelector("polyline")!.getAttribute("points")!.split(" ");
  expect(a.querySelector("svg")).toHaveAttribute("aria-hidden", "true");
  expect(points(a)).toHaveLength(24);
  expect(points(a).slice(-3)).toEqual(["86,18", "90,10", "94,2"]);
  // Never seen in the range: a flat line at the bottom.
  expect(points(c).every((p) => p.endsWith(",18"))).toBe(true);
  expect(screen.queryByText(/^Only the first/)).toBeNull();
});

test("says that there are more patterns than shown", async () => {
  list.mockResolvedValue(
    answer(
      Array.from({ length: 300 }, (_, i) => pattern({ id: `p${i}` })),
      { truncated: true },
    ),
  );
  open();
  expect(
    await screen.findByText("Only the first 300 patterns are shown."),
  ).toBeInTheDocument();
});

test("an open row has the newest three lines and a link to all", async () => {
  const lines = deferred<LogPage>();
  logs.mockReturnValueOnce(lines.promise);
  list.mockResolvedValue(answer([pattern(), pattern({ id: "p2" })]));
  open("/patterns?range=7d&level=error");
  await screen.findByText("2 patterns");
  const [first, second] = rows();
  expect(first).toHaveAttribute("aria-expanded", "false");
  fireEvent.click(first);
  expect(first).toHaveAttribute("aria-expanded", "true");
  expect(screen.getByText("Loading…")).toBeInTheDocument();
  const { start, end } = lastQuery();
  expect(logs).toHaveBeenCalledExactlyOnceWith(
    {
      q: "",
      app: "",
      host: "",
      container: "",
      stream: "",
      level: "",
      fields: ["pattern=p1"],
      muted: false,
      start,
      end,
    },
    undefined,
    3,
  );
  // A page never ends inside a timestamp: the hub may send more.
  await act(async () =>
    lines.resolve(page(["one", "two", "three", "four"].map(line))),
  );
  const shown = within(first.closest("li")!).getAllByRole("listitem");
  expect(shown.map((l) => l.textContent)).toEqual([
    "26 Dec 14:41:37.902web1netraone",
    "26 Dec 14:41:37.902web1netratwo",
    "26 Dec 14:41:37.902web1netrathree",
  ]);
  expect(screen.getByRole("link", { name: "View lines" })).toHaveAttribute(
    "href",
    "/?field=pattern%3Dp1&range=7d",
  );

  fireEvent.click(second);
  expect(first).toHaveAttribute("aria-expanded", "true");
  expect(
    await screen.findByText("No lines in this range."),
  ).toBeInTheDocument();
  fireEvent.click(second);
  fireEvent.click(first);
  expect(screen.queryByRole("link", { name: "View lines" })).toBeNull();
});

test("failed sample lines can be asked for again", async () => {
  logs
    .mockRejectedValueOnce(new Error("log store unavailable"))
    .mockResolvedValueOnce(page([line("one")]));
  list.mockResolvedValue(answer([pattern()]));
  open();
  await screen.findByText("1 pattern");
  fireEvent.click(rows()[0]);
  expect(await screen.findByRole("alert")).toHaveTextContent("unavailable");
  fireEvent.click(button("Retry"));
  expect(await screen.findByText("one")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("Mute reloads the list; the row stays open", async () => {
  const sent = deferred<void>();
  const reloaded = deferred<PatternList>();
  mute.mockReturnValueOnce(sent.promise);
  list
    .mockResolvedValueOnce(answer([pattern()]))
    .mockReturnValueOnce(reloaded.promise);
  open("/patterns?app=flow&show=new");
  await screen.findByText("1 pattern");
  fireEvent.click(rows()[0]);
  fireEvent.click(button("Mute"));
  expect(mute).toHaveBeenCalledExactlyOnceWith("p1");
  expect(button("Mute")).toBeDisabled();
  expect(list).toHaveBeenCalledTimes(1);
  await act(async () => sent.resolve());
  expect(list).toHaveBeenCalledTimes(2);
  expect(lastQuery()).toMatchObject({ app: "flow", show: "new" });
  // Until the list knows of it, another click would do the same again.
  expect(button("Mute")).toBeDisabled();
  await act(async () => reloaded.resolve(answer([pattern({ muted: true })])));
  expect(button("Unmute")).toBeEnabled();
  expect(rows()[0]).toHaveAttribute("aria-expanded", "true");
  // Muting changes no app names.
  expect(facets).toHaveBeenCalledTimes(1);
  expect(
    await screen.findByText("No lines in this range."),
  ).toBeInTheDocument();
});

test("a muted row unmutes without being opened", async () => {
  list
    .mockResolvedValueOnce(answer([pattern({ muted: true })]))
    .mockResolvedValueOnce(answer([pattern()]));
  open();
  fireEvent.click(
    await screen.findByRole("button", { name: "Unmute dial <*> failed" }),
  );
  expect(unmute).toHaveBeenCalledExactlyOnceWith("p1");
  await waitFor(() => expect(screen.queryByText("muted")).toBeNull());
  expect(list).toHaveBeenCalledTimes(2);
  expect(mute).not.toHaveBeenCalled();
  expect(rows()).toHaveLength(1);
});

test("a refused mute says why at its row", async () => {
  mute.mockRejectedValueOnce(
    new ApiError(409, "at most 300 patterns can be muted"),
  );
  list.mockResolvedValue(answer([pattern(), pattern({ id: "p2" })]));
  open();
  await screen.findByText("2 patterns");
  fireEvent.click(rows()[1]);
  fireEvent.click(button("Mute"));
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent(
    /^Could not mute: at most 300 patterns can be muted/,
  );
  expect(alert.closest("li")).toBe(rows()[1].closest("li"));
  expect(rows()).toHaveLength(2);
  expect(list).toHaveBeenCalledTimes(1);
  expect(button("Mute")).toBeEnabled();
  fireEvent.click(button("Retry"));
  expect(mute).toHaveBeenCalledTimes(2);
  await waitFor(() => expect(list).toHaveBeenCalledTimes(2));
  expect(screen.queryByRole("alert")).toBeNull();
  await settled();
});

// The hub muted it, only the answer was lost: its Retry must not unmute.
test("a failed mute is retried as a mute until a new list is there", async () => {
  mute.mockRejectedValue(new Error("connection lost"));
  const reloaded = deferred<PatternList>();
  list
    .mockResolvedValueOnce(answer([pattern()]))
    .mockReturnValueOnce(reloaded.promise);
  open();
  await screen.findByText("1 pattern");
  fireEvent.click(rows()[0]);
  fireEvent.click(button("Mute"));
  await screen.findByRole("alert");
  fireEvent.click(button("Refresh"));
  fireEvent.click(button("Retry"));
  expect(mute).toHaveBeenCalledTimes(2);
  expect(await screen.findByRole("alert")).toHaveTextContent("Could not mute");

  await act(async () => reloaded.resolve(answer([pattern({ muted: true })])));
  expect(button("Unmute")).toBeEnabled();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(unmute).not.toHaveBeenCalled();
});

// The answer comes after the list that already says muted.
test("a mute that fails after a reload is still retried as a mute", async () => {
  const sent = deferred<void>();
  mute.mockReturnValueOnce(sent.promise);
  list
    .mockResolvedValueOnce(answer([pattern()]))
    .mockResolvedValue(answer([pattern({ muted: true })]));
  open();
  await screen.findByText("1 pattern");
  fireEvent.click(rows()[0]);
  fireEvent.click(button("Mute"));
  fireEvent.click(button("Refresh"));
  await screen.findByRole("button", { name: "Unmute" });
  await act(async () => sent.reject(new Error("connection lost")));
  expect(screen.getByRole("alert")).toHaveTextContent("Could not mute");
  fireEvent.click(button("Retry"));
  expect(mute).toHaveBeenCalledTimes(2);
  expect(unmute).not.toHaveBeenCalled();
  await waitFor(() => expect(list).toHaveBeenCalledTimes(3));
  await settled();
});

test("a failed unmute says so and is retried as one", async () => {
  unmute.mockRejectedValueOnce(new Error("connection lost"));
  list.mockResolvedValue(answer([pattern({ muted: true })]));
  open();
  fireEvent.click(
    await screen.findByRole("button", { name: "Unmute dial <*> failed" }),
  );
  expect(await screen.findByRole("alert")).toHaveTextContent(
    /^Could not unmute: connection lost/,
  );
  fireEvent.click(button("Retry"));
  expect(unmute).toHaveBeenCalledTimes(2);
  await waitFor(() => expect(list).toHaveBeenCalledTimes(2));
  await settled();
  expect(mute).not.toHaveBeenCalled();
});

test("a failed search keeps the last list and can be retried", async () => {
  list
    .mockRejectedValueOnce(new Error("log store unavailable"))
    .mockResolvedValueOnce(answer([pattern()]))
    .mockRejectedValueOnce(new Error("log store unavailable"));
  open();
  expect(await screen.findByRole("alert")).toHaveTextContent("unavailable");
  expect(screen.queryByText("No patterns match")).toBeNull();
  fireEvent.click(button("Retry"));
  expect(await screen.findByText("1 pattern")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();

  fireEvent.click(button("Refresh"));
  expect(facets).toHaveBeenCalledTimes(2);
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "Showing the last data.",
  );
  expect(rows()).toHaveLength(1);
});

test("a late answer of an earlier search is dropped", async () => {
  const first = deferred<PatternList>();
  const failing = deferred<PatternList>();
  list
    .mockReturnValueOnce(first.promise)
    .mockReturnValueOnce(failing.promise)
    .mockResolvedValueOnce(answer([pattern({ template: "current" })]));
  open();
  choose("Level", "error");
  choose("Level", "info");
  expect(await screen.findByText("current")).toBeInTheDocument();
  await act(async () => {
    first.resolve(answer([pattern({ template: "late" })]));
    failing.reject(new Error("too late"));
  });
  expect(screen.getByText("current")).toBeInTheDocument();
  expect(screen.queryByText("late")).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("what the client sends to the hub", async () => {
  const api =
    await vi.importActual<typeof import("../api/client")>("../api/client");
  const fetched = vi.fn(
    async (_path: string, _init?: RequestInit) =>
      new Response(JSON.stringify(answer([]))),
  );
  vi.stubGlobal("fetch", fetched);
  const range = { start: "a", end: "b" };
  await api.getPatterns({ ...range, app: "", level: "warn", show: "all" });
  await api.getPatterns({ ...range, app: "i/o", level: "", show: "muted" });
  await api.mutePattern("p/1");
  await api.unmutePattern("p1");
  await api.getLogs(
    {
      ...range,
      q: "",
      app: "",
      host: "",
      container: "",
      stream: "",
      level: "",
      fields: ["pattern=p1"],
      muted: true,
    },
    undefined,
    3,
  );
  expect(
    fetched.mock.calls.map(
      ([path, init]) => `${init?.method ?? "GET"} ${path}`,
    ),
  ).toEqual([
    "GET /api/v1/patterns?start=a&end=b&show=all&level=warn",
    "GET /api/v1/patterns?start=a&end=b&show=muted&level=all&app=i%2Fo",
    "PUT /api/v1/patterns/p%2F1/mute",
    "DELETE /api/v1/patterns/p1/mute",
    "GET /api/v1/logs?start=a&end=b&level=all&limit=3&field=pattern%3Dp1&muted=hide",
  ]);
});
