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
  getProblems,
  getSystemStats,
  setProblemState,
  type AppStat,
  type AppStats,
  type LogHistogram,
} from "../api/client";
import { refreshMs } from "../data";
import { forgetAll } from "../load";
import { pick } from "../test/combobox";
import { minutesAgo, problem, problemList } from "../test/problems";
import { OverviewPage } from "./Overview";

vi.mock("../api/client", () => ({
  getAppStats: vi.fn(),
  getLogHistogram: vi.fn(),
  getProblems: vi.fn(),
  getSystemStats: vi.fn(),
  setProblemState: vi.fn(),
}));

const apps = vi.mocked(getAppStats);
const problems = vi.mocked(getProblems);
const histogram = vi.mocked(getLogHistogram);
const system = vi.mocked(getSystemStats);

const counted = {
  start: "2026-12-25T13:00:00Z",
  end: "2026-12-26T13:00:00Z",
  stepSeconds: 3600,
};

beforeEach(() => {
  apps.mockReset().mockResolvedValue(appStats([app("netra")]));
  problems.mockReset().mockResolvedValue(problemList());
  histogram.mockReset().mockResolvedValue(volume());
  // The tiles have their own tests.
  system.mockReset().mockRejectedValue(new Error("not here"));
  vi.mocked(setProblemState).mockReset().mockResolvedValue(undefined);
});

afterEach(() => {
  window.history.replaceState(null, "", "/");
});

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

function volume(): LogHistogram {
  const none = { error: 0, warn: 0, info: 0, debug: 0, none: 0 };
  return {
    ...counted,
    buckets: [
      { ...none, time: counted.start, error: 3, info: 7 },
      { ...none, time: "2026-12-25T14:00:00Z", info: 2 },
    ],
  };
}

function open(url = "/") {
  window.history.replaceState(null, "", url);
  return render(<OverviewPage />);
}

const button = (name: string) => screen.getByRole("button", { name });
const url = () => new URLSearchParams(window.location.search);
const appLink = (name: string) => screen.findByRole("link", { name });
const rowOf = async (name: string) => (await appLink(name)).closest("li")!;
const section = () => screen.getByRole("region", { name: "Apps" });
const details = (name: string) =>
  screen.getByRole("region", { name: `Details of ${name}` });
// The app table's calls: the tile of today's lines asks for no app.
const volumes = () => histogram.mock.calls.filter(([q]) => q.ownapp);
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
  expect(within(section()).getByText("Loading…")).toBeInTheDocument();
  await rowOf("netra");
  expect(section()).toHaveTextContent(
    /3 apps, most errors first.*25 Dec 14:00 – 26 Dec 14:00/,
  );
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
  expect(screen.queryByText(/no earlier period/)).toBeNull();
  expect(document.title).toMatch(/Overview$/);
  expect(target(await appLink("netra"))).toEqual([
    "/logs",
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
    open();
    const row = await rowOf("netra");
    expect(screen.getByText(`Per ${per}`)).toBeInTheDocument();
    expect(
      within(row).getByRole("img", { name: `Errors per ${per}` }),
    ).toBeInTheDocument();
  },
);

test("without an earlier period nothing is compared", async () => {
  apps.mockResolvedValue(
    appStats([app("netra", { errors: 50 })], { previous: false }),
  );
  open();
  const row = await rowOf("netra");
  expect(row.querySelector(".o-change")).toHaveTextContent("—");
  expect(row).not.toHaveClass("loud");
  expect(section()).toHaveTextContent("no earlier period to compare with");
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
  expect(within(row).getByRole("img", { name: "Lines per hour" })).toHaveClass(
    "spark-muted",
  );
  // A level would find nothing.
  expect(target(await appLink("postgres"))).toEqual([
    "/logs",
    { ownapp: "postgres", range: "24h" },
  ]);
});

test("the chevron opens an app's histogram under its row", async () => {
  apps.mockResolvedValue(appStats([app("netra"), app("flow")]));
  open("/?range=1h");
  await rowOf("netra");
  expect(volumes()).toEqual([]);
  fireEvent.click(button("Details of netra"));
  expect(window.location.pathname).toBe("/");
  expect(url().get("open")).toBe("netra");
  expect(url().get("range")).toBe("1h");
  expect(button("Details of netra")).toHaveAttribute("aria-expanded", "true");
  expect(await rowOf("netra")).toContainElement(details("netra"));

  const panel = within(details("netra"));
  expect(await panel.findByText("12 lines")).toBeInTheDocument();
  // Its own lines, as its row counts them.
  expect(volumes()).toEqual([
    [
      {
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
      },
    ],
  ]);
  expect(target(panel.getByRole("link", { name: "Open in Logs" }))).toEqual([
    "/logs",
    { ownapp: "netra", range: "1h" },
  ]);

  // One at a time.
  fireEvent.click(button("Details of flow"));
  expect(screen.queryByRole("region", { name: "Details of netra" })).toBeNull();
  fireEvent.click(button("Details of flow"));
  expect(url().has("open")).toBe(false);
  expect(screen.queryByRole("region", { name: "Details of flow" })).toBeNull();
});

test("a bar of the open app leads to its lines in the logs", async () => {
  open("/?open=netra");
  fireEvent.click(await screen.findByRole("button", { name: /3 error/ }));
  expect(window.location.pathname).toBe("/logs");
  expect(Object.fromEntries(url())).toEqual({
    ownapp: "netra",
    start: "2026-12-25T13:00:00.000Z",
    end: "2026-12-25T14:00:00.000Z",
  });
});

test("the range switch loads the apps for that range, not the problems", async () => {
  open("/?open=netra");
  await screen.findByText("12 lines");
  expect(apps).toHaveBeenLastCalledWith("24h");
  expect(button("24 h")).toHaveAttribute("aria-pressed", "true");

  fireEvent.click(button("7 d"));
  expect(url().get("range")).toBe("7d");
  await waitFor(() => expect(volumes()).toHaveLength(2));
  expect(apps).toHaveBeenLastCalledWith("168h");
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
  expect(problems).toHaveBeenCalledTimes(1);
});

test("Refresh loads everything again and keeps the rows meanwhile", async () => {
  open();
  await rowOf("netra");
  await waitFor(() => expect(button("Refresh")).not.toHaveClass("busy"));
  let answer!: (stats: AppStats) => void;
  apps.mockReturnValueOnce(new Promise((resolve) => (answer = resolve)));
  fireEvent.click(button("Refresh"));
  expect(button("Refresh")).toHaveClass("busy");
  // Not dimmed: they answer the same question.
  expect((await rowOf("netra")).closest(".stale")).toBeNull();
  await act(async () => answer(appStats([app("flow")])));
  await rowOf("flow");
  expect(screen.queryByRole("link", { name: "netra" })).toBeNull();
  expect(problems).toHaveBeenCalledTimes(2);
  expect(system).toHaveBeenCalledTimes(2);
});

test("every half minute the figures change where they stand", async () => {
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  try {
    apps.mockResolvedValue(
      appStats([app("netra", { errors: 5 }), app("flow", { errors: 1 })]),
    );
    open("/?open=netra");
    await rowOf("flow");
    await waitFor(() => expect(button("Refresh")).not.toHaveClass("busy"));
    await waitFor(() => expect(histogram).toHaveBeenCalledTimes(2));
    expect(screen.getByText(/^Updated \d\d:\d\d:\d\d$/)).toBeInTheDocument();

    apps.mockResolvedValue(
      appStats([app("caddy", { errors: 40 }), app("flow", { errors: 9 })], {
        end: "2026-12-26T13:00:30Z",
      }),
    );
    await act(async () => {
      vi.advanceTimersByTime(refreshMs);
    });
    expect(
      [...section().querySelectorAll(".o-app")].map((a) => a.textContent),
    ).toEqual(["netra", "flow"]);
    expect(
      screen.getByRole("button", { name: /^List changed/ }),
    ).toBeInTheDocument();
    // netra logged nothing in the range any more.
    expect(section()).toHaveTextContent("1 app, most errors first");
    const errors = (await rowOf("flow")).querySelector(".o-errors")!;
    expect(errors).toHaveTextContent("9");
    expect(errors.firstChild).toHaveClass("flash");
    expect(button("Refresh")).not.toHaveClass("busy");
    expect(problems).toHaveBeenCalledTimes(2);
    expect(system).toHaveBeenCalledTimes(2);
    // The tile's and the open app's.
    await waitFor(() => expect(histogram).toHaveBeenCalledTimes(4));

    // By hand they are sorted again.
    fireEvent.click(button("Refresh"));
    await waitFor(() =>
      expect(
        [...section().querySelectorAll(".o-app")].map((a) => a.textContent),
      ).toEqual(["caddy", "flow"]),
    );
  } finally {
    vi.useRealTimers();
  }
});

test("a refresh that fails by itself adds no note, the next one goes on", async () => {
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  try {
    open("/?open=netra");
    await rowOf("netra");
    await waitFor(() => expect(button("Refresh")).not.toHaveClass("busy"));
    await within(details("netra")).findByText("12 lines");
    const halfMinute = () =>
      act(async () => {
        vi.advanceTimersByTime(refreshMs);
      });

    // The apps come, the open one's chart does not.
    histogram.mockRejectedValue(new Error("down"));
    apps.mockImplementation(async () => appStats([app("netra")]));
    await halfMinute();
    expect(
      await screen.findByText("The chart could not be refreshed."),
    ).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();

    for (const load of [apps, problems, system])
      load.mockRejectedValue(new Error("down"));
    await halfMinute();
    await waitFor(() =>
      expect(screen.getByText(/^Updated/)).toHaveClass("late"),
    );
    expect(problems).toHaveBeenCalledTimes(3);
    expect(screen.queryByRole("alert")).toBeNull();
    expect(details("netra")).toHaveTextContent("12 lines");
    await halfMinute();
    expect(problems).toHaveBeenCalledTimes(4);
  } finally {
    vi.useRealTimers();
  }
});

test("without data a retry by itself shows no table under the error", async () => {
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  try {
    apps.mockRejectedValue(new Error("down"));
    open();
    expect(await screen.findByRole("alert")).toHaveTextContent("down");
    apps.mockReturnValue(never());
    await waitFor(() => expect(button("Refresh")).not.toHaveClass("busy"));
    await act(async () => {
      vi.advanceTimersByTime(refreshMs);
    });
    expect(apps).toHaveBeenCalledTimes(2);
    expect(within(section()).queryByText("Loading…")).toBeNull();
    expect(section().querySelector(".panel")).toBeNull();
  } finally {
    vi.useRealTimers();
  }
});

// A request that is not answered.
const never = <T,>() => new Promise<T>(() => {});

test("coming back shows the last answers at once, the decisions in them", async () => {
  problems.mockResolvedValue(
    problemList({
      new: [problem("a", { template: "a 42" }), problem("b")],
    }),
  );
  const { unmount } = open();
  await rowOf("netra");
  fireEvent.click(
    within((await screen.findByText("a 42")).closest("li")!).getByRole(
      "button",
      { name: "Done" },
    ),
  );
  await screen.findByText("1 new problem");
  unmount();

  apps.mockReturnValue(never());
  problems.mockReturnValue(never());
  open();
  expect(screen.getByText("1 new problem")).toBeInTheDocument();
  expect(screen.queryByText("a 42")).toBeNull();
  expect(screen.getByRole("link", { name: "netra" })).toBeInTheDocument();
  expect(screen.queryByText("Loading…")).toBeNull();
  // It asks for newer ones meanwhile.
  expect(apps).toHaveBeenCalledTimes(2);
  expect(problems).toHaveBeenCalledTimes(2);
});

test("a decision that needs the hub leaves no last answer from before it", async () => {
  problems.mockResolvedValue(
    problemList({ new: [problem("a")], truncated: true }),
  );
  const { unmount } = open();
  await screen.findByText("1 new problem");
  problems.mockReturnValue(never());
  fireEvent.click(button("Done"));
  await waitFor(() => expect(problems).toHaveBeenCalledTimes(2));
  unmount();
  open();
  expect(screen.queryByText("1 new problem")).toBeNull();
  expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
    /^Problems$/,
  );
});

test("the placeholders have the last visit's rows and the table's head", async () => {
  const height = vi
    .spyOn(HTMLElement.prototype, "offsetHeight", "get")
    .mockImplementation(function (this: HTMLElement) {
      return this.matches(".pb-fresh") ? 321 : 0;
    });
  try {
    const list = ["netra", "flow", "caddy"].map((name) => app(name));
    apps.mockResolvedValue(appStats(list));
    problems.mockResolvedValue(problemList({ new: [problem("a")] }));
    const { unmount } = open("/?range=1h");
    await rowOf("netra");
    await screen.findByText("1 new problem");
    unmount();
    // The page is opened again: only the sizes are still there.
    forgetAll();
    expect(JSON.stringify(localStorage)).not.toContain("netra");

    apps.mockReturnValue(never());
    problems.mockReturnValue(never());
    open("/?range=1h");
    expect(section().querySelectorAll(".orow .skeleton")).toHaveLength(9);
    expect(screen.getByText("vs. previous 1 h")).toBeInTheDocument();
    expect(screen.getByText("Per 2 min")).toBeInTheDocument();
    expect(document.querySelector<HTMLElement>(".pb-fresh")!.style.height).toBe(
      "321px",
    );
    // There were no lists below.
    expect(document.querySelector(".pb-groups")).toBeNull();
  } finally {
    height.mockRestore();
  }
});

test("an earlier request's answer never replaces a newer one's", async () => {
  let answer!: (stats: AppStats) => void;
  apps.mockReturnValueOnce(new Promise((resolve) => (answer = resolve)));
  open();
  fireEvent.click(button("1 h"));
  await rowOf("netra");
  await act(async () => answer(appStats([app("late")])));
  expect(await appLink("netra")).toBeInTheDocument();
  expect(screen.queryByRole("link", { name: "late" })).toBeNull();
});

test("the table counts each app's new problems and leads to them", async () => {
  apps.mockResolvedValue(appStats([app("netra"), app("flow")]));
  problems.mockResolvedValue(
    problemList({
      new: [problem("a"), problem("b"), problem("c", { app: "trakk" })],
      known: [problem("k", { app: "flow", state: "known" })],
    }),
  );
  open("/?range=7d");
  await screen.findByText("3 new problems");
  expect((await rowOf("flow")).querySelector(".o-problems")).toBeNull();
  fireEvent.click(
    await screen.findByRole("button", { name: "2 new in netra" }),
  );
  expect(Object.fromEntries(url())).toEqual({ range: "7d", app: "netra" });
  expect(screen.getByText("2 new problems in netra")).toBeInTheDocument();
  pick("App", "");
  expect(url().has("app")).toBe(false);
});

test("a decision reads nothing again, the table counts on", async () => {
  problems.mockResolvedValue(
    problemList({
      new: [problem("a", { template: "a 42" }), problem("b")],
    }),
  );
  open("/?problem=a");
  await screen.findByRole("button", { name: "2 new in netra" });
  fireEvent.click(
    within(screen.getByText("a 42").closest("li")!).getByRole("button", {
      name: "Done",
    }),
  );
  expect(
    await screen.findByRole("button", { name: "1 new in netra" }),
  ).toBeInTheDocument();
  // React runs the effects still pending, a load among them, before it draws
  // anything else.
  render(<></>);
  expect(problems).toHaveBeenCalledExactlyOnceWith("a");
  expect(apps).toHaveBeenCalledTimes(1);
  expect(system).toHaveBeenCalledTimes(1);
});

test("the parts fail apart", async () => {
  apps.mockRejectedValueOnce(new Error("log store down"));
  problems.mockResolvedValue(
    problemList({ new: [problem("a", { template: "a 42" })] }),
  );
  open();
  expect(await screen.findByText("a 42")).toBeInTheDocument();
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("Could not load the apps: log store down");
  fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
  await rowOf("netra");
  expect(problems).toHaveBeenCalledTimes(1);

  problems.mockRejectedValueOnce(new Error("too slow"));
  await waitFor(() => expect(button("Refresh")).not.toHaveClass("busy"));
  fireEvent.click(button("Refresh"));
  expect(await screen.findByRole("alert")).toHaveTextContent("too slow");
  expect(await rowOf("netra")).toBeInTheDocument();
});

test("an open app's histogram can be tried again", async () => {
  histogram.mockImplementation((q) =>
    q.ownapp
      ? Promise.reject(new Error("too slow"))
      : Promise.resolve(volume()),
  );
  open("/?open=netra");
  await rowOf("netra");
  const panel = within(details("netra"));
  expect(await panel.findByRole("alert")).toHaveTextContent("too slow");
  histogram.mockResolvedValue(volume());
  fireEvent.click(panel.getByRole("button", { name: "Retry" }));
  expect(await panel.findByText("12 lines")).toBeInTheDocument();
  expect(panel.queryByRole("alert")).toBeNull();
});

test("no app logged", async () => {
  apps.mockResolvedValue(appStats([]));
  open();
  expect(
    await screen.findByText("No app logged in this range"),
  ).toBeInTheDocument();
  expect(section()).toHaveTextContent("0 apps");
});
