import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";

import {
  getAppStats,
  getLogHistogram,
  getMessageStats,
  type AppStat,
  type AppStats,
  type LogHistogram,
  type MessageStat,
  type MessageStats,
} from "../api/client";
import { OverviewPage } from "./Overview";

vi.mock("../api/client", () => ({
  getAppStats: vi.fn(),
  getLogHistogram: vi.fn(),
  getMessageStats: vi.fn(),
}));

const apps = vi.mocked(getAppStats);
const messages = vi.mocked(getMessageStats);
const histogram = vi.mocked(getLogHistogram);

const counted = {
  start: "2026-12-25T13:00:00Z",
  end: "2026-12-26T13:00:00Z",
  stepSeconds: 3600,
};

beforeEach(() => {
  apps.mockReset().mockResolvedValue(appStats([app("netra")]));
  messages.mockReset().mockResolvedValue(messageStats([]));
  histogram.mockReset().mockResolvedValue(volume());
});

afterEach(() => {
  window.history.replaceState(null, "", "/");
});

const minutesAgo = (n: number) =>
  new Date(Date.now() - (n + 0.5) * 60_000).toISOString();

function app(name: string, over: Partial<AppStat> = {}): AppStat {
  return {
    app: name,
    hosts: ["web1"],
    raw: false,
    lines: 100,
    errors: 0,
    warns: 0,
    prevErrors: 0,
    lastError: null,
    buckets: [
      { time: counted.start, errors: 0, warns: 0, lines: 60 },
      { time: "2026-12-25T14:00:00Z", errors: 5, warns: 0, lines: 40 },
    ],
    ...over,
  };
}

function appStats(list: AppStat[], over: Partial<AppStats> = {}): AppStats {
  return { ...counted, previous: true, apps: list, ...over };
}

function message(
  pattern: string,
  over: Partial<MessageStat> = {},
): MessageStat {
  return {
    id: pattern,
    pattern,
    level: "error",
    app: "netra",
    count: 1,
    new: false,
    firstSeen: null,
    lastSeen: minutesAgo(1),
    buckets: [0, 1],
    ...over,
  };
}

function messageStats(
  list: MessageStat[],
  over: Partial<MessageStats> = {},
): MessageStats {
  return {
    ...counted,
    previous: true,
    messages: list,
    muted: 0,
    ...over,
  };
}

function volume(): LogHistogram {
  return {
    ...counted,
    buckets: [
      { time: counted.start, error: 3, warn: 0, info: 7, debug: 0, none: 0 },
      {
        time: "2026-12-25T14:00:00Z",
        error: 0,
        warn: 0,
        info: 2,
        debug: 0,
        none: 0,
      },
    ],
  };
}

const manyMessages = (n: number) =>
  messageStats(Array.from({ length: n }, (_, i) => message(`message ${i}`)));

function open(url = "/overview") {
  window.history.replaceState(null, "", url);
  render(<OverviewPage />);
}

// A promise the test settles by hand.
function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((res) => {
    resolve = res;
  });
  return { promise, resolve };
}

const button = (name: string) => screen.getByRole("button", { name });
const url = () => new URLSearchParams(window.location.search);
const appLink = (name: string) => screen.findByRole("link", { name });
const rowOf = async (name: string) => (await appLink(name)).closest("li")!;
const section = () => screen.getByRole("region", { name: "Top messages" });
const details = (name: string) =>
  screen.getByRole("region", { name: `Details of ${name}` });
// A link's path and query.
const target = (link: HTMLElement) => {
  const to = new URL(link.getAttribute("href")!, "http://hub");
  return [to.pathname, Object.fromEntries(to.searchParams)];
};

test("lists the apps in the hub's order with their numbers", async () => {
  apps.mockResolvedValue(
    appStats([
      app("netra", {
        hosts: ["nuc-1", "web1"],
        lines: 9780,
        errors: 1367,
        warns: 289,
        prevErrors: 311,
        lastError: minutesAgo(14),
      }),
      app("flow", { errors: 9, warns: 31 }),
      app("smaug"),
    ]),
  );
  open();
  expect(screen.getAllByText("Loading…")).toHaveLength(1);
  expect(await screen.findByText("3 apps")).toBeInTheDocument();
  expect(screen.queryByText("Loading…")).toBeNull();
  const rows = screen
    .getAllByRole("button", { name: /^Details of/ })
    .map((b) => b.closest("li")!);
  expect(
    rows.map((r) => [...r.querySelectorAll("a, span")].map((c) => c.innerHTML)),
  ).toEqual([
    expect.arrayContaining(["netra", "nuc-1, web1", "9,780", "1,367", "289"]),
    expect.arrayContaining(["flow", "web1", "100", "9", "31"]),
    expect.arrayContaining(["smaug", "web1", "100", "0", "0"]),
  ]);
  expect(within(rows[0]).getByText("14 min ago")).toBeInTheDocument();
  expect(rows[2].querySelector(".o-last")).toHaveTextContent("—");
  expect(
    within(rows[0]).getByRole("img", { name: "Errors per hour" }),
  ).toHaveClass("spark-bad");
  expect(screen.getByText("vs. previous 24 h")).toBeInTheDocument();
  expect(
    screen.getByText("25 Dec 14:00 – 26 Dec 14:00", { exact: false }),
  ).toBeInTheDocument();
  expect(screen.queryByText(/no earlier period/)).toBeNull();
  expect(document.title).toMatch(/Overview$/);
  expect(screen.getByRole("heading", { name: "Overview" })).toHaveClass(
    "sr-only",
  );
  expect(target(await appLink("netra"))).toEqual([
    "/",
    { ownapp: "netra", range: "24h", level: "warn" },
  ]);
});

test.each([
  { errors: 44, prevErrors: 10, text: "+340 %", loud: true },
  { errors: 20, prevErrors: 10, text: "+100 %", loud: true },
  { errors: 19, prevErrors: 9, text: "+111 %", loud: true },
  { errors: 18, prevErrors: 9, text: "+100 %", loud: false },
  { errors: 100, prevErrors: 60, text: "+67 %", loud: false },
  { errors: 88, prevErrors: 100, text: "-12 %", loud: false },
  { errors: 0, prevErrors: 4, text: "-100 %", loud: false },
  { errors: 999, prevErrors: 1000, text: "0 %", loud: false },
  { errors: 10, prevErrors: 0, text: "new", loud: true },
  { errors: 9, prevErrors: 0, text: "new", loud: false },
  { errors: 0, prevErrors: 0, text: "—", loud: false },
])(
  "$errors errors after $prevErrors read $text, loud: $loud",
  async ({ errors, prevErrors, text, loud }) => {
    apps.mockResolvedValue(appStats([app("netra", { errors, prevErrors })]));
    open();
    const row = await rowOf("netra");
    expect(row.querySelector(".o-change")!.textContent).toBe(text);
    expect(row.classList.contains("loud")).toBe(loud);
  },
);

test.each([
  { stepSeconds: 120, per: "2 min" },
  { stepSeconds: 3600, per: "hour" },
  { stepSeconds: 21600, per: "6 h" },
])(
  "steps of $stepSeconds s are headed Per $per",
  async ({ stepSeconds, per }) => {
    apps.mockResolvedValue(appStats([app("netra")], { stepSeconds }));
    messages.mockResolvedValue(
      messageStats([message("down")], { stepSeconds }),
    );
    open();
    const row = await rowOf("netra");
    await screen.findByText("down");
    expect(
      screen.getAllByText(/^Per /).map((heading) => heading.textContent),
    ).toEqual([`Per ${per}`, `Per ${per}`]);
    expect(
      within(row).getByRole("img", { name: `Errors per ${per}` }),
    ).toBeInTheDocument();
  },
);

test("without an earlier period nothing is compared", async () => {
  apps.mockResolvedValue(
    appStats([app("netra", { errors: 50 })], { previous: false }),
  );
  messages.mockResolvedValue(messageStats([], { previous: false }));
  open();
  const row = await rowOf("netra");
  expect(row.querySelector(".o-change")).toHaveTextContent("—");
  expect(row).not.toHaveClass("loud");
  expect(screen.getAllByText(/no earlier period to compare with/)).toHaveLength(
    1,
  );
});

test("a raw app shows its volume and no 0 for what it cannot tell", async () => {
  apps.mockResolvedValue(
    appStats([app("postgres", { raw: true, lines: 2914 })]),
  );
  open();
  const row = await rowOf("postgres");
  expect(within(row).getByText("no levels (raw)")).toBeInTheDocument();
  expect(within(row).getByText("2,914")).toBeInTheDocument();
  expect(within(row).queryByText("0")).toBeNull();
  expect(within(row).getAllByText("—")).toHaveLength(2);
  expect(within(row).getByRole("img", { name: "Lines per hour" })).toHaveClass(
    "spark-muted",
  );
  // A level would find nothing.
  expect(target(await appLink("postgres"))).toEqual([
    "/",
    { ownapp: "postgres", range: "24h" },
  ]);
});

test("the chevron opens an app's histogram and messages under its row", async () => {
  apps.mockResolvedValue(appStats([app("netra"), app("flow")]));
  messages.mockImplementation((_, { app: of } = {}) =>
    Promise.resolve(messageStats(of ? [message(`${of} is down`)] : [])),
  );
  open("/overview?range=1h");
  await rowOf("netra");
  expect(histogram).not.toHaveBeenCalled();
  fireEvent.click(button("Details of netra"));
  expect(window.location.pathname).toBe("/overview");
  expect(url().get("open")).toBe("netra");
  expect(url().get("range")).toBe("1h");
  expect(button("Details of netra")).toHaveAttribute("aria-expanded", "true");
  expect(await rowOf("netra")).toContainElement(details("netra"));

  const panel = within(details("netra"));
  expect(await panel.findByText("12 lines")).toBeInTheDocument();
  expect(
    target((await panel.findByText("netra is down")).closest("a")!),
  ).toEqual(["/", { field: "pattern=netra is down", range: "1h" }]);
  // Its own lines, as its row counts them.
  expect(histogram).toHaveBeenCalledExactlyOnceWith({
    start: counted.start,
    end: counted.end,
    q: "",
    app: "",
    ownapp: "netra",
    host: "",
    container: "",
    stream: "",
    level: "",
    fields: [],
    muted: false,
  });
  expect(messages).toHaveBeenLastCalledWith("1h", { app: "netra", limit: 6 });
  expect(target(panel.getByRole("link", { name: "Open in Logs" }))).toEqual([
    "/",
    { ownapp: "netra", range: "1h" },
  ]);

  // One at a time.
  fireEvent.click(button("Details of flow"));
  expect(await screen.findByText("flow is down")).toBeInTheDocument();
  expect(screen.queryByRole("region", { name: "Details of netra" })).toBeNull();
  fireEvent.click(button("Details of flow"));
  expect(url().has("open")).toBe(false);
  expect(screen.queryByRole("region", { name: "Details of flow" })).toBeNull();
});

test("a bar of the open app leads to its lines in the logs", async () => {
  open("/overview?open=netra");
  fireEvent.click(await screen.findByRole("button", { name: /3 error/ }));
  expect(window.location.pathname).toBe("/");
  expect(Object.fromEntries(url())).toEqual({
    ownapp: "netra",
    start: "2026-12-25T13:00:00.000Z",
    end: "2026-12-25T14:00:00.000Z",
  });
});

test("the range switch loads everything for that range", async () => {
  open("/overview?open=netra");
  await screen.findByText("12 lines");
  expect(apps).toHaveBeenLastCalledWith("24h");
  expect(button("24 h")).toHaveAttribute("aria-pressed", "true");

  fireEvent.click(button("7 d"));
  expect(url().get("range")).toBe("7d");
  await waitFor(() => expect(histogram).toHaveBeenCalledTimes(2));
  expect(apps).toHaveBeenLastCalledWith("168h");
  expect(messages).toHaveBeenCalledWith("168h", { app: "", limit: 10 });
  expect(messages).toHaveBeenLastCalledWith("168h", { app: "netra", limit: 6 });
  expect(screen.getByText("vs. previous 7 d")).toBeInTheDocument();

  fireEvent.click(button("1 h"));
  await waitFor(() => expect(apps).toHaveBeenLastCalledWith("1h"));
  // The default is not in the URL.
  fireEvent.click(button("24 h"));
  expect(url().has("range")).toBe(false);
  await waitFor(() => expect(apps).toHaveBeenLastCalledWith("24h"));
  expect(apps).toHaveBeenCalledTimes(4);
  // The one chosen already.
  fireEvent.click(button("24 h"));
  expect(apps).toHaveBeenCalledTimes(4);
});

test("Refresh loads again and keeps the rows meanwhile", async () => {
  open();
  await rowOf("netra");
  const next = deferred<AppStats>();
  apps.mockReturnValueOnce(next.promise);
  fireEvent.click(button("Refresh"));
  expect(screen.getByText("Loading…")).toBeInTheDocument();
  expect((await rowOf("netra")).closest(".stale")).not.toBeNull();
  expect(button("Refresh")).toBeDisabled();
  await act(async () => next.resolve(appStats([app("flow")])));
  expect((await rowOf("flow")).closest(".stale")).toBeNull();
  expect(screen.queryByRole("link", { name: "netra" })).toBeNull();
  expect(messages).toHaveBeenCalledTimes(2);
});

test("an earlier request's answer never replaces a newer one's", async () => {
  const [slow, slowMessages] = [deferred<AppStats>(), deferred<MessageStats>()];
  apps.mockReturnValueOnce(slow.promise);
  messages.mockReturnValueOnce(slowMessages.promise);
  messages.mockResolvedValue(messageStats([message("newer")]));
  open();
  fireEvent.click(button("1 h"));
  await rowOf("netra");
  await screen.findByText("newer");
  await act(async () => {
    slow.resolve(appStats([app("late")]));
    slowMessages.resolve(messageStats([message("older")]));
  });
  expect(await appLink("netra")).toBeInTheDocument();
  expect(screen.queryByRole("link", { name: "late" })).toBeNull();
  expect(screen.getByText("newer")).toBeInTheDocument();
  expect(screen.queryByText("older")).toBeNull();
});

test("top messages: placeholders, badge, first and last seen, link", async () => {
  messages.mockResolvedValue(
    messageStats([
      message("dial <*> refused", {
        id: "p1",
        count: 1212,
        new: true,
        firstSeen: minutesAgo(30),
        lastSeen: minutesAgo(5),
      }),
      message("probe <*> slow", { id: "p2", level: "warn", app: "trakk" }),
    ]),
  );
  open("/overview?range=7d");
  const [first, second] = await within(section()).findAllByRole("link");
  expect(first).toHaveTextContent(
    "1,212errornetranewdial <*> refused30 min ago5 min ago",
  );
  expect(within(first).getByText("<*>")).toHaveClass("ph");
  expect(within(first).getByText("new")).toHaveClass("tag", "tag-new");
  expect(second).toHaveTextContent("1warntrakkprobe <*> slowearlier1 min ago");
  expect(within(second).queryByText("new")).toBeNull();
  expect(
    within(second).getByRole("img", { name: "Count per hour" }),
  ).toHaveClass("spark-warn");
  expect(target(first)).toEqual(["/", { field: "pattern=p1", range: "7d" }]);
  expect(target(second)).toEqual(["/", { field: "pattern=p2", range: "7d" }]);
  // Fewer than asked for: there are no more.
  expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
});

test("an empty list says why, never that there are no errors", async () => {
  apps.mockResolvedValue(
    appStats([app("netra"), app("flow"), app("postgres", { raw: true })]),
  );
  messages.mockImplementation((_, { app: of } = {}) =>
    Promise.resolve(
      messageStats([], { muted: of === "netra" ? 2 : of ? 0 : 1200 }),
    ),
  );
  open();
  await rowOf("netra");
  const text = (container: HTMLElement) =>
    container.querySelector(".empty")?.textContent;
  const muted = await screen.findByRole("link", { name: "1,200 muted" });
  expect(text(section())).toBe(
    "No unmuted warning or error patterns (1,200 muted)",
  );
  expect(target(muted)).toEqual(["/patterns", { show: "muted" }]);

  for (const [name, reason] of [
    ["netra", "No unmuted warning or error patterns (2 muted)"],
    ["flow", "No warning or error patterns in this range"],
    ["postgres", "No levels: this app's lines are raw"],
  ]) {
    fireEvent.click(button(`Details of ${name}`));
    fireEvent.change(screen.getByRole("combobox", { name: "App" }), {
      target: { value: name },
    });
    await waitFor(() => {
      expect(text(details(name))).toBe(reason);
      expect(text(section())).toBe(reason);
    });
    if (name === "netra")
      expect(
        target(within(section()).getByRole("link", { name: "2 muted" })),
      ).toEqual(["/patterns", { show: "muted", app: "netra" }]);
  }
});

test("the app filter narrows the messages only", async () => {
  apps.mockResolvedValue(appStats([app("trakk"), app("flow")]));
  open("/overview?app=gone");
  const filter = screen.getByRole("combobox", { name: "App" });
  await rowOf("trakk");
  expect(filter).toHaveValue("gone");
  expect([...filter.children].map((o) => o.textContent)).toEqual([
    "All apps",
    "flow",
    "gone",
    "trakk",
  ]);
  fireEvent.change(filter, { target: { value: "flow" } });
  expect(url().get("app")).toBe("flow");
  await waitFor(() =>
    expect(messages).toHaveBeenLastCalledWith("24h", {
      app: "flow",
      limit: 10,
    }),
  );
  expect(apps).toHaveBeenCalledTimes(1);
});

test("Show more asks for a longer list while the answer was full", async () => {
  messages.mockImplementation((_, { limit = 0 } = {}) =>
    Promise.resolve(manyMessages(limit)),
  );
  open();
  for (const limit of [25, 50, 100]) {
    const more = await screen.findByRole("button", { name: "Show more" });
    await waitFor(() => expect(more).toBeEnabled());
    fireEvent.click(more);
    expect(messages).toHaveBeenLastCalledWith("24h", { app: "", limit });
    expect(await screen.findByText(`message ${limit - 1}`)).toBeInTheDocument();
  }
  // The hub's maximum.
  expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();

  // Another app starts over.
  fireEvent.change(screen.getByRole("combobox"), {
    target: { value: "netra" },
  });
  expect(messages).toHaveBeenLastCalledWith("24h", { app: "netra", limit: 10 });
  await waitFor(() => expect(screen.queryByText("message 10")).toBeNull());
});

test("failed messages leave the apps, and Retry loads only them", async () => {
  messages.mockRejectedValueOnce(new Error("log store down"));
  open();
  await rowOf("netra");
  expect(await screen.findByRole("alert")).toHaveTextContent("log store down");
  expect(section()).toContainElement(screen.getByRole("alert"));
  fireEvent.click(button("Retry"));
  expect(
    await screen.findByText("No warning or error patterns in this range"),
  ).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(apps).toHaveBeenCalledTimes(1);
});

test("failed apps leave the messages, later ones the last table", async () => {
  apps.mockRejectedValueOnce(new Error("log store down"));
  messages.mockResolvedValue(messageStats([message("still here")]));
  open();
  expect(await screen.findByText("still here")).toBeInTheDocument();
  expect(await screen.findByRole("alert")).toHaveTextContent("log store down");
  expect(section()).not.toContainElement(screen.getByRole("alert"));
  fireEvent.click(button("Retry"));
  await rowOf("netra");

  apps.mockRejectedValueOnce("gone");
  fireEvent.click(button("Refresh"));
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "gone Showing the last data.",
  );
  expect(await rowOf("netra")).toBeInTheDocument();
});

test("an open app's failed half leaves the other", async () => {
  histogram.mockRejectedValueOnce(new Error("too slow"));
  open("/overview?open=netra");
  await rowOf("netra");
  const panel = within(details("netra"));
  expect(await panel.findByRole("alert")).toHaveTextContent("too slow");
  expect(
    await panel.findByText("No warning or error patterns in this range"),
  ).toBeInTheDocument();
  fireEvent.click(panel.getByRole("button", { name: "Retry" }));
  expect(await panel.findByText("12 lines")).toBeInTheDocument();
  expect(panel.queryByRole("alert")).toBeNull();

  messages.mockImplementation((_, { app: of } = {}) =>
    of
      ? Promise.reject(new Error("no messages"))
      : Promise.resolve(messageStats([])),
  );
  fireEvent.click(button("Refresh"));
  expect(await panel.findByRole("alert")).toHaveTextContent("no messages");
  expect(panel.getByText("12 lines")).toBeInTheDocument();
  expect(within(section()).queryByRole("alert")).toBeNull();
});

test("no app logged", async () => {
  apps.mockResolvedValue(appStats([]));
  open();
  expect(
    await screen.findByText("No app logged in this range"),
  ).toBeInTheDocument();
  expect(screen.getByText("0 apps")).toBeInTheDocument();
});
