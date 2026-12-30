import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { useCallback, useState } from "react";

import {
  getProblems,
  groupProblem,
  setProblemState,
  ungroupProblem,
  type Problem,
  type ProblemList,
} from "../api/client";
import { refreshMs, usePoll } from "../data";
import { useLoad } from "../load";
import { optionsOf, pick } from "../test/combobox";
import { minutesAgo, problem, problemList } from "../test/problems";
import { Problems, trendOf, useDecisions } from "./Problems";

vi.mock("../api/client", () => ({
  getProblems: vi.fn(),
  groupProblem: vi.fn(),
  setProblemState: vi.fn(),
  ungroupProblem: vi.fn(),
}));

const load = vi.mocked(getProblems);
const save = vi.mocked(setProblemState);
const merge = vi.mocked(groupProblem);
const ungroup = vi.mocked(ungroupProblem);

beforeEach(() => {
  load.mockReset().mockResolvedValue(problemList());
  save.mockReset().mockResolvedValue(undefined);
  merge.mockReset();
  ungroup.mockReset().mockResolvedValue(undefined);
  // jsdom has the element, but neither of these.
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
  HTMLDialogElement.prototype.close = function () {
    this.open = false;
  };
});

afterEach(() => {
  const proto = HTMLDialogElement.prototype as Partial<HTMLDialogElement>;
  delete proto.showModal;
  delete proto.close;
});

function Page({ asked = "" }: { asked?: string }) {
  const [app, setApp] = useState("");
  const [tick, setTick] = useState(0);
  const problems = useDecisions(
    useLoad(
      useCallback(() => getProblems(asked), [asked]),
      tick,
    ),
  );
  usePoll(problems.refresh, tick);
  return (
    <Problems
      problems={problems}
      app={app}
      asked={asked}
      busy={problems.busy}
      at={problems.at}
      late={problems.late}
      onApp={setApp}
      onRefresh={() => setTick((t) => t + 1)}
    />
  );
}

async function open(list: ProblemList, asked = "") {
  load.mockResolvedValue({ ...list, askedId: asked });
  render(<Page asked={asked} />);
  await waitFor(() => expect(screen.queryByText("Loading…")).toBeNull());
}

const button = (name: string) => screen.getByRole("button", { name });
const title = () => screen.getByRole("heading", { level: 1 }).textContent;
// msg finds a log line, whose parts are elements of their own.
const msg = (text: string) => (_: string, el: Element | null) =>
  !!el?.matches(".pb-msg") && el.textContent === text;
const rowOf = (text: string) => screen.getByText(msg(text)).closest("li")!;
const blocks = () => [...document.querySelectorAll<HTMLElement>(".blk")];
const linesIn = (el: ParentNode) =>
  [...el.querySelectorAll(".pb-msg")].map((m) => m.textContent);
const actions = (row: HTMLElement) =>
  within(row)
    .getAllByRole("button")
    .map((b) => b.textContent);
const group = (name: string) => screen.getByText(new RegExp(`^${name} \\(`));
const unfold = (name: string) => {
  const details = group(name).closest("details")!;
  details.open = true;
  fireEvent(details, new Event("toggle"));
};
const decide = (text: string, name: string) =>
  fireEvent.click(within(rowOf(text)).getByRole("button", { name }));
const more = (row: HTMLElement) =>
  within(row).getByRole("button", { name: "More actions" });
// openMenu answers what the row's menu holds.
const openMenu = (row: HTMLElement) => {
  fireEvent.click(more(row));
  return screen.getAllByRole("menuitem");
};
const choose = (row: HTMLElement, name: string) => {
  openMenu(row);
  fireEvent.click(screen.getByRole("menuitem", { name }));
};
// What a click changes is on screen before the effect that reads again has run.
const readTimes = async (n: number) => {
  await waitFor(() => expect(load.mock.calls.length).toBeGreaterThanOrEqual(n));
  expect(load).toHaveBeenCalledTimes(n);
};
const notReadAgain = () => {
  // React runs the effects still pending before it draws anything else.
  render(<></>);
  expect(load).toHaveBeenCalledTimes(1);
};

test("a problem says what, where, how long and what to do", async () => {
  await open(
    problemList({
      new: [
        problem("dial", {
          hosts: ["ark", "zen"],
          count: 1412,
          since: minutesAgo(190),
          hits: [...Array<number>(45).fill(0), 10, 400, 1002],
        }),
        problem("probe", {
          level: "warn",
          line: null,
          lastSeen: null,
          count: 0,
          hosts: [],
          doneAt: minutesAgo(60 * 24 * 2 + 50),
        }),
      ],
    }),
  );
  expect(title()).toBe("2 new problems");
  const row = rowOf("dial 42");
  // Its app and hosts stand in the block's head.
  expect(row).toHaveTextContent(/^errordial 42For 3 h/);
  expect(row.closest(".blk")!.querySelector(".blk-head")).toHaveTextContent(
    "netraon ark, zen1 error, 1 warning",
  );
  expect(row).toHaveTextContent(
    "For 3 h, 1,412 times in the last 24 h, increasing. Last 2 min ago.",
  );
  expect(actions(row)).toEqual(["Known", "Done", "Ignore", "⋯"]);
  expect(
    within(row).getByRole("link", { name: /^dial 42 ?For 3 h, 1,412 times/ }),
  ).toHaveAttribute("href", "/logs?field=pattern%3Ddial&range=7d");
  // Without a line its template, and it is back.
  const back = screen.getByText("Back after 2 days").closest("li")!;
  expect(back).toHaveTextContent("probe <*>");
  expect(within(back).getByText("<*>")).toHaveClass("ph");
  expect(back).toHaveTextContent("none in the last 24 h.");
  expect(back).not.toHaveTextContent("Last ");
  expect(row).not.toHaveTextContent("Back after");
});

test.each([
  { what: "too short", since: 100, last: [1, 2, 90], want: "" },
  { what: "more", since: 130, last: [1, 2, 3, 9], want: "increasing" },
  { what: "less", since: 130, last: [9, 9, 1, 1], want: "decreasing" },
  { what: "even", since: 130, last: [9, 9, 8, 9], want: "steady" },
  { what: "too few to tell", since: 130, last: [0, 0, 1, 8], want: "" },
  { what: "none", since: 9000, last: [0], want: "" },
])("the trend: $what", ({ since, last, want }) => {
  const p: Problem = problem("p", {
    since: minutesAgo(since),
    hits: [...Array<number>(48 - last.length).fill(0), ...last],
    count: last.reduce((a, b) => a + b, 0),
  });
  expect(trendOf(p, Date.now())).toBe(want);
});

// Six problems p0 to p5, each of an app of its own.
const sixApps = () =>
  Array.from({ length: 6 }, (_, i) => problem(`p${i}`, { app: `app${i}` }));

test("five apps first with all they have, then all", async () => {
  await open(
    problemList({ new: [...sixApps(), problem("more", { app: "app0" })] }),
  );
  expect(title()).toBe("7 new problems");
  expect(blocks()).toHaveLength(5);
  expect(linesIn(blocks()[0])).toEqual(["p0 42", "more 42"]);
  expect(screen.queryByText(msg("p5 42"))).toBeNull();
  fireEvent.click(button("Show all 7"));
  expect(blocks()).toHaveLength(6);
  expect(screen.getByText(msg("p5 42"))).toBeInTheDocument();
  fireEvent.click(button("Show fewer"));
  expect(blocks()).toHaveLength(5);
  expect(screen.queryByText(msg("p5 42"))).toBeNull();

  expect(optionsOf("App")).toEqual([
    "All apps",
    ...sixApps().map((p) => p.app),
  ]);
  // One of the hidden apps, by itself.
  pick("App", "app5");
  expect(title()).toBe("1 new problem in app5");
  expect(linesIn(document)).toEqual(["p5 42"]);
  expect(screen.queryByRole("button", { name: /^Show / })).toBeNull();
});

test("an app with many problems shows them all", async () => {
  await open(
    problemList({
      new: Array.from({ length: 9 }, (_, i) => problem(`p${i}`)),
    }),
  );
  expect(blocks()).toHaveLength(1);
  expect(linesIn(blocks()[0])).toHaveLength(9);
  expect(screen.queryByRole("button", { name: /^Show / })).toBeNull();
});

test("new problems are bundled by app, apps and problems in the hub's order", async () => {
  await open(
    problemList({
      new: [
        problem("t1", { app: "trakk", hosts: ["zen"] }),
        problem("n1", { app: "netra", hosts: ["ark"] }),
        problem("t2", { app: "trakk", hosts: ["ark", "zen"] }),
        problem("c1", { app: "caddy", level: "warn", hosts: [] }),
        problem("t3", { app: "trakk", level: "warn", hosts: ["ark"] }),
        problem("n2", { app: "netra", level: "warn", hosts: ["ark"] }),
        problem("t4", {
          app: "trakk",
          level: "info",
          hosts: ["zen", "ark"],
          doneAt: minutesAgo(5000),
        }),
      ],
    }),
  );
  expect(blocks().map(linesIn)).toEqual([
    ["t1 42", "t2 42", "t3 42", "t4 42"],
    ["n1 42", "n2 42"],
    ["c1 42"],
  ]);
  const heads = [...document.querySelectorAll(".blk-head")];
  expect(heads.map((h) => h.textContent)).toEqual([
    "trakkon ark, zen2 errors, 1 warning, 1 other",
    "netraon ark1 error, 1 warning",
    "caddy1 warning",
  ]);
  expect(
    screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent),
  ).toEqual(["trakk", "netra", "caddy"]);
  // An entry says its level, not its app, and its hosts where the head's are
  // others.
  expect(rowOf("t1 42")).toHaveTextContent(/^errort1 42on zenFor/);
  expect(rowOf("t2 42")).toHaveTextContent(/^errort2 42For/);
  expect(rowOf("t4 42")).toHaveTextContent(/^infot4 42Back after 3 daysFor/);
  expect(rowOf("n2 42")).toHaveTextContent(/^warnn2 42For/);
  expect(rowOf("t1 42")).toHaveClass("tone-bad");
  expect(rowOf("t3 42")).toHaveClass("tone-warn");
  expect(rowOf("t4 42")).toHaveClass("tone-quiet");

  // A block goes with its last problem.
  decide("c1 42", "Done");
  await waitFor(() => expect(blocks()).toHaveLength(2));
});

test("the line is tinted by its parts", async () => {
  const line = "2026-12-29T14:36:11Z ERROR dial 10.0.0.9: refused";
  const template = "<*> ERROR dial <*>: refused";
  await open(
    problemList({
      new: [
        problem("a", { line, template }),
        problem("b", { line: "ERROR b", template: "other <*>" }),
      ],
    }),
  );
  const parts = [...rowOf(line).querySelector(".pb-msg")!.children];
  expect(parts.map((s) => [s.className, s.textContent])).toEqual([
    ["ln-time", "2026-12-29T14:36:11Z"],
    ["ln-level", "ERROR"],
    ["ln-var", "10.0.0.9"],
  ]);
  // One that does not fit its template is not.
  expect(rowOf("ERROR b").querySelector(".pb-msg")!.children).toHaveLength(0);
});

test("a last line within the hour stands out, until the clock passes it", () => {
  vi.useFakeTimers();
  try {
    vi.setSystemTime(Date.parse("2026-12-04T12:00:00Z"));
    const last = (id: string, minutes: number) =>
      problem(id, {
        lastSeen: new Date(Date.now() - minutes * 60_000).toISOString(),
      });
    const data = problemList({ new: [last("a", 59), last("b", 61)] });
    const problems: ReturnType<typeof useDecisions> = {
      data,
      answer: data,
      gone: new Set(),
      waiting: [],
      others: [],
      lines: false,
      show: () => {},
      at: Date.now(),
      asked: true,
      stale: false,
      loading: false,
      busy: false,
      error: undefined,
      recovered: false,
      late: undefined,
      hide: () => {},
      retry: () => {},
      reload: () => {},
      refresh: () => {},
      decide: () => false,
      undo: () => {},
      regrouped: () => {},
    };
    const { unmount } = render(
      <Problems
        problems={problems}
        app=""
        asked=""
        busy={false}
        onApp={() => {}}
        onRefresh={() => {}}
      />,
    );
    const fresh = (id: string) =>
      rowOf(`${id} 42`).querySelector(".fresh")?.textContent;
    expect(fresh("a")).toBe("Last 59 min ago.");
    expect(rowOf("b 42")).toHaveTextContent("Last 1 h ago.");
    expect(fresh("b")).toBeUndefined();
    act(() => {
      vi.advanceTimersByTime(60_000);
    });
    expect(rowOf("a 42")).toHaveTextContent("Last 1 h ago.");
    expect(fresh("a")).toBeUndefined();
    // Its interval is of the fake clock.
    unmount();
  } finally {
    vi.useRealTimers();
  }
});

test("without a new problem the title says so, no empty panel follows", async () => {
  await open(problemList());
  expect(title()).toBe("No new problems");
  expect(document.querySelector(".panel")).toBeNull();
});

test("the lists below are closed, each with its own actions", async () => {
  await open(
    problemList({
      known: [problem("k", { state: "known" })],
      noLevel: [problem("n", { level: "" })],
      ignored: [problem("i", { state: "ignored" })],
      truncated: true,
    }),
  );
  expect(title()).toBe("No new problems");
  expect(screen.getByText(/There are more/)).toBeInTheDocument();
  for (const [name, line, want] of [
    ["Known, still going on", "k 42", ["Done", "Ignore", "⋯"]],
    // Known would change nothing there.
    ["Level unknown", "n 42", ["Done", "Ignore", "⋯"]],
    ["Ignored", "i 42", ["Stop ignoring", "⋯"]],
  ] as const) {
    expect(screen.queryByText(msg(line))).toBeNull();
    const details = group(name).closest("details")!;
    details.open = true;
    fireEvent(details, new Event("toggle"));
    expect(actions(rowOf(line))).toEqual(want);
    // Flat rows, each with its app.
    expect(rowOf(line)).toHaveTextContent(/^netraon web1/);
    expect(rowOf(line)).toHaveClass(
      line === "n 42" ? "tone-quiet" : "tone-bad",
    );
    expect(rowOf(line).querySelector(".ln-var")).toHaveTextContent("42");
  }
  expect(blocks()).toHaveLength(0);
  expect(rowOf("n 42")).toHaveTextContent("no level");
});

test("a decision is saved and moves its row, nothing is read again, Undo takes it back", async () => {
  const changed = vi.fn();
  window.addEventListener("app:problems", changed);
  await open(problemList({ new: [problem("a"), problem("b")] }));
  decide("a 42", "Done");
  expect(save).toHaveBeenCalledExactlyOnceWith("a", "done");
  await waitFor(() => expect(screen.queryByText(msg("a 42"))).toBeNull());
  expect(title()).toBe("1 new problem");
  expect(screen.getByRole("status")).toHaveTextContent(
    "Done. You are told if it comes back.",
  );
  expect(changed).toHaveBeenCalledTimes(1);

  fireEvent.click(button("Undo"));
  expect(save).toHaveBeenLastCalledWith("a", "new");
  expect(await screen.findByText(msg("a 42"))).toBeInTheDocument();
  expect(screen.queryByRole("status")).toBeNull();
  expect(title()).toBe("2 new problems");
  expect(changed).toHaveBeenCalledTimes(2);
  notReadAgain();
  window.removeEventListener("app:problems", changed);
});

test("Known and Ignore move the row to their list, Stop ignoring on from there", async () => {
  await open(
    problemList({
      new: [problem("a", { count: 7 }), problem("b")],
      known: [
        problem("k9", { state: "known", count: 9 }),
        problem("k5", { state: "known", count: 5 }),
      ],
    }),
  );
  decide("a 42", "Known");
  await screen.findByText("Known, still going on (3)");
  unfold("Known, still going on");
  const known = () =>
    linesIn(group("Known, still going on").closest("details")!);
  expect(known()).toEqual(["k9 42", "a 42", "k5 42"]);
  expect(actions(rowOf("a 42"))).toEqual(["Done", "Ignore", "⋯"]);
  expect(
    within(rowOf("a 42")).getByRole("button", { name: "Done" }),
  ).toBeEnabled();

  decide("b 42", "Ignore");
  await screen.findByText("Ignored (1)");
  expect(title()).toBe("No new problems");
  // Only the latest can be taken back, the one before stays.
  fireEvent.click(button("Undo"));
  await waitFor(() => expect(title()).toBe("1 new problem"));
  expect(known()).toContain("a 42");

  decide("b 42", "Ignore");
  await screen.findByText("Ignored (1)");
  unfold("Ignored");
  decide("b 42", "Stop ignoring");
  await screen.findByText("Known, still going on (4)");
  notReadAgain();
});

test("two decisions saved at once both count", async () => {
  await open(problemList({ new: [problem("a"), problem("b"), problem("c")] }));
  const saved: (() => void)[] = [];
  save.mockImplementation(
    () => new Promise<void>((resolve) => saved.push(resolve)),
  );
  decide("a 42", "Done");
  decide("b 42", "Done");
  await act(async () => saved.forEach((done) => done()));
  expect(title()).toBe("1 new problem");
  expect(load).toHaveBeenCalledTimes(1);
});

test.each(["truncated", "uncounted"] as const)(
  "a list that is %s is read again after a decision and its Undo",
  async (flag) => {
    await open(problemList({ new: [problem("a")], [flag]: true }));
    let answer!: (list: ProblemList) => void;
    load.mockReturnValueOnce(new Promise((resolve) => (answer = resolve)));
    fireEvent.click(button("Done"));
    await screen.findByRole("status");
    await readTimes(2);
    // Nothing moves before the answer.
    expect(title()).toBe("1 new problem");
    await act(async () => answer(problemList({ [flag]: true })));
    expect(title()).toBe("No new problems");

    load.mockResolvedValue(problemList({ new: [problem("a")], [flag]: true }));
    fireEvent.click(button("Undo"));
    expect(await screen.findByText(msg("a 42"))).toBeInTheDocument();
    expect(load).toHaveBeenCalledTimes(3);
  },
);

test.each([
  { name: "Known", state: "known", list: "known" },
  { name: "Ignore", state: "ignored", list: "ignored" },
] as const)(
  "one that came back is read again after $name: its age changes",
  async ({ name, state, list }) => {
    const back = problem("a", { doneAt: minutesAgo(5000) });
    await open(problemList({ new: [back] }));
    let answer!: (list: ProblemList) => void;
    load.mockReturnValueOnce(new Promise((resolve) => (answer = resolve)));
    decide("a 42", name);
    await screen.findByRole("status");
    await readTimes(2);
    // Nothing moves before the answer.
    expect(title()).toBe("1 new problem");
    expect(document.querySelector("details")).toBeNull();

    const row = problem("a", { state, since: minutesAgo(60 * 24 * 9 + 50) });
    await act(async () => answer(problemList({ [list]: [row] })));
    expect(title()).toBe("No new problems");
    unfold(name === "Known" ? "Known, still going on" : "Ignored");
    expect(rowOf("a 42")).toHaveTextContent("For 9 days");
  },
);

test("new data replaces what was moved, Undo then reads again", async () => {
  await open(problemList({ new: [problem("a"), problem("b")] }));
  decide("a 42", "Done");
  await waitFor(() => expect(title()).toBe("1 new problem"));
  load.mockResolvedValue(
    problemList({ new: [problem("b"), problem("c"), problem("d")] }),
  );
  fireEvent.click(button("Refresh"));
  await waitFor(() => expect(title()).toBe("3 new problems"));
  load.mockResolvedValue(
    problemList({
      new: [problem("a"), problem("b"), problem("c"), problem("d")],
    }),
  );
  fireEvent.click(button("Undo"));
  await waitFor(() => expect(title()).toBe("4 new problems"));
  expect(load).toHaveBeenCalledTimes(3);
});

// The refresh that comes by itself.
describe("a background refresh", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  });
  afterEach(() => {
    vi.useRealTimers();
  });
  const halfMinute = () =>
    act(async () => {
      vi.advanceTimersByTime(refreshMs);
    });
  const pill = () => screen.queryByRole("button", { name: /^\+/ });
  const shownLines = () => linesIn(document.querySelector(".pb-fresh")!);

  test("new problems wait to be shown, the rows stay where they are", async () => {
    await open(problemList({ new: [problem("a"), problem("b")] }));
    load.mockResolvedValue(
      problemList({
        new: [
          problem("c", { app: "flow" }),
          problem("b", { count: 7 }),
          problem("a"),
        ],
      }),
    );
    await halfMinute();
    expect(pill()).toHaveTextContent(/^\+1 new.·.Show$/);
    expect(title()).toBe("2 new problems");
    expect(shownLines()).toEqual(["a 42", "b 42"]);
    expect(screen.getByText("7 times")).toHaveClass("flash");

    fireEvent.click(pill()!);
    expect(title()).toBe("3 new problems");
    expect(shownLines()).toEqual(["c 42", "b 42", "a 42"]);
    expect(pill()).toBeNull();
    expect(screen.getByRole("heading", { level: 1 })).toHaveFocus();
    expect(load).toHaveBeenCalledTimes(2);
  });

  test("the waiting ones are counted for the app shown, Refresh shows them", async () => {
    await open(
      problemList({ new: [problem("a"), problem("f", { app: "flow" })] }),
    );
    await pick("App", "netra");
    // As from the hub: every answer is another object.
    load.mockImplementation(async () =>
      problemList({
        new: [
          problem("a"),
          problem("f", { app: "flow" }),
          problem("g", { app: "flow" }),
        ],
      }),
    );
    await halfMinute();
    expect(load).toHaveBeenCalledTimes(2);
    expect(pill()).toBeNull();
    await pick("App", "flow");
    expect(pill()).toHaveTextContent("+1 new");
    fireEvent.click(button("Refresh"));
    await waitFor(() => expect(title()).toBe("2 new problems in flow"));
    expect(pill()).toBeNull();
  });

  test("one decided elsewhere keeps its place, but not its buttons", async () => {
    await open(problemList({ new: [problem("a"), problem("b")] }));
    load.mockImplementation(async () => problemList({ new: [problem("b")] }));
    await halfMinute();
    expect(shownLines()).toEqual(["a 42", "b 42"]);
    expect(title()).toBe("1 new problem");
    const row = within(rowOf("a 42"));
    expect(row.getByText("no longer listed")).toBeInTheDocument();
    for (const b of row.getAllByRole("button")) expect(b).toBeDisabled();
    fireEvent.click(button("Refresh"));
    await waitFor(() => expect(shownLines()).toEqual(["b 42"]));
  });

  test("one decided here is dropped, not marked", async () => {
    await open(problemList({ new: [problem("a"), problem("b")] }));
    decide("a 42", "Done");
    await waitFor(() => expect(shownLines()).toEqual(["b 42"]));
    load.mockResolvedValue(problemList({ new: [problem("b")] }));
    await halfMinute();
    expect(load).toHaveBeenCalledTimes(2);
    expect(shownLines()).toEqual(["b 42"]);
    expect(screen.queryByText("no longer listed")).toBeNull();
  });

  // What the page is made of, but for the time it is from.
  const boxes = () =>
    [...document.querySelectorAll("p, li, .panel, .error-note")].length;

  test("the note that a link's problem is gone stands through a refresh", async () => {
    await open(problemList(), "gone");
    const note = screen.getByText("The problem you followed a link to is gone");
    let answer!: (list: ProblemList) => void;
    load.mockReturnValueOnce(new Promise((resolve) => (answer = resolve)));
    await halfMinute();
    expect(load).toHaveBeenCalledTimes(2);
    expect(note).toBeInTheDocument();
    await act(async () => answer(problemList({ askedId: "gone" })));
    expect(note).toBeInTheDocument();
  });

  test("without data a retry by itself puts no placeholders under the error", async () => {
    load.mockRejectedValue(new Error("down"));
    render(<Page />);
    expect(screen.getByText("Loading…")).toBeInTheDocument();
    expect(await screen.findByRole("alert")).toHaveTextContent("down");
    expect(screen.queryByText("Loading…")).toBeNull();
    load.mockReturnValue(new Promise(() => {}));
    await halfMinute();
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.queryByText("Loading…")).toBeNull();
    // One the user asks for says that it loads.
    fireEvent.click(button("Refresh"));
    expect(screen.getByText("Loading…")).toBeInTheDocument();
  });

  test("additions to the other lists wait too", async () => {
    const known = (id: string) => problem(id, { state: "known" });
    await open(problemList({ new: [problem("a")], known: [known("k")] }));
    unfold("Known, still going on");
    load.mockImplementation(async () =>
      problemList({
        new: [problem("a")],
        known: [known("k"), known("l")],
        ignored: [problem("i", { state: "ignored" })],
      }),
    );
    const before = boxes();
    await halfMinute();
    expect(load).toHaveBeenCalledTimes(2);
    expect(boxes()).toBe(before);
    expect(screen.queryByText(msg("l 42"))).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: /^List changed/ }));
    expect(rowOf("l 42")).toBeInTheDocument();
    expect(group("Ignored")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^List changed/ })).toBeNull();
  });

  test("a slow log store changes no line and adds no note", async () => {
    await open(problemList({ new: [problem("a")] }));
    load.mockImplementation(async () =>
      problemList({
        new: [problem("a", { line: "", lastSeen: null })],
        incomplete: true,
      }),
    );
    const before = boxes();
    await halfMinute();
    expect(load).toHaveBeenCalledTimes(2);
    expect(shownLines()).toEqual(["a 42"]);
    expect(boxes()).toBe(before);
    expect(screen.queryByText(/log store is slow/)).toBeNull();
    fireEvent.click(button("Refresh"));
    expect(await screen.findByText(/log store is slow/)).toBeInTheDocument();
  });

  test("a failure is said beside the time, and the refresh goes on", async () => {
    await open(problemList({ new: [problem("a")] }));
    load.mockRejectedValue(new Error("down"));
    const before = boxes();
    await halfMinute();
    const time = screen.getByText(/^Updated/);
    expect(time).toHaveClass("late");
    expect(time).toHaveAttribute("title", "The last refresh failed: down");
    expect(screen.queryByRole("alert")).toBeNull();
    expect(boxes()).toBe(before);

    // Asked for, it is told in full, and that keeps its place.
    fireEvent.click(button("Refresh"));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Could not load the problems: down");
    load.mockImplementation(async () => problemList({ new: [problem("a")] }));
    const told = boxes();
    await halfMinute();
    expect(load).toHaveBeenCalledTimes(4);
    expect(time).not.toHaveClass("late");
    expect(boxes()).toBe(told);
    expect(screen.getByText(/has loaded since/)).toBeInTheDocument();
    fireEvent.click(button("Hide"));
    expect(screen.queryByText(/has loaded since/)).toBeNull();
  });

  test("it waits for an open menu and for the dialog it opens", async () => {
    await open(problemList({ new: [problem("a")] }));
    openMenu(rowOf("a 42"));
    await halfMinute();
    expect(load).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("menuitem", { name: "Group similar…" }));
    const dialog = await screen.findByRole("dialog");
    load.mockResolvedValue(problemList({ new: [problem("a"), problem("b")] }));
    await halfMinute();
    expect(pill()).toBeNull();
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(pill()).not.toBeNull());
  });

  test("it waits for a decision being saved", async () => {
    await open(problemList({ new: [problem("a"), problem("b")] }));
    let saved!: () => void;
    save.mockReturnValueOnce(new Promise<void>((resolve) => (saved = resolve)));
    decide("a 42", "Done");
    await halfMinute();
    expect(load).toHaveBeenCalledTimes(1);
    load.mockResolvedValue(problemList({ new: [problem("b")] }));
    await act(async () => saved());
    await readTimes(2);
    expect(shownLines()).toEqual(["b 42"]);
    expect(screen.queryByText("no longer listed")).toBeNull();
  });
});

test("a decision during a load asks once more: that answer may not know it", async () => {
  await open(problemList({ new: [problem("a"), problem("b")] }));
  let early!: (list: ProblemList) => void;
  load.mockReturnValueOnce(new Promise((resolve) => (early = resolve)));
  fireEvent.click(button("Refresh"));
  load.mockResolvedValue(problemList({ new: [problem("b")] }));
  decide("a 42", "Done");
  await waitFor(() => expect(title()).toBe("1 new problem"));
  expect(load).toHaveBeenCalledTimes(3);
  await act(async () =>
    early(problemList({ new: [problem("a"), problem("b")] })),
  );
  expect(title()).toBe("1 new problem");
});

test("a decision saved after new data came asks once more", async () => {
  await open(problemList({ new: [problem("a")] }));
  let saved!: () => void;
  save.mockReturnValueOnce(new Promise<void>((resolve) => (saved = resolve)));
  fireEvent.click(button("Done"));
  load.mockResolvedValue(problemList({ new: [problem("a"), problem("b")] }));
  fireEvent.click(button("Refresh"));
  await waitFor(() => expect(title()).toBe("2 new problems"));
  load.mockResolvedValue(problemList({ new: [problem("b")] }));
  await act(async () => saved());
  await waitFor(() => expect(title()).toBe("1 new problem"));
  expect(load).toHaveBeenCalledTimes(3);
});

// Only errors are announced: no message is promised for the others.
test.each([
  { level: "error", ifBack: "You are told if it comes back." },
  { level: "warn", ifBack: "It is listed as new if it comes back." },
  { level: "", ifBack: "It is listed as new if it comes back." },
] as const)("what Done says at level '$level'", async ({ level, ifBack }) => {
  await open(problemList({ new: [problem("a", { level })] }));
  expect(button("Done")).toHaveAttribute("title", `Gone from here. ${ifBack}`);
  fireEvent.click(button("Done"));
  expect((await screen.findByRole("status")).firstChild).toHaveTextContent(
    `Done. ${ifBack}`,
  );
});

test("a decision that failed stays at its row and can be tried again", async () => {
  await open(problemList({ new: [problem("a")] }));
  save.mockRejectedValueOnce(new Error("at most 300 problems can be ignored"));
  fireEvent.click(button("Ignore"));
  const alert = await within(rowOf("a 42")).findByRole("alert");
  expect(alert).toHaveTextContent(
    "Could not save “Ignore”: at most 300 problems can be ignored",
  );
  expect(screen.getByText(msg("a 42"))).toBeInTheDocument();
  fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
  expect(await screen.findByText("No new problems")).toBeInTheDocument();
  expect(save.mock.calls).toEqual([
    ["a", "ignored"],
    ["a", "ignored"],
  ]);
  notReadAgain();
});

test("the buttons wait until the list knows the decision", async () => {
  await open(
    problemList({ new: [problem("a"), problem("b")], truncated: true }),
  );
  let answer!: (list: ProblemList) => void;
  load.mockReturnValueOnce(new Promise((resolve) => (answer = resolve)));
  decide("a 42", "Known");
  await screen.findByRole("status");
  expect(
    within(rowOf("a 42")).getByRole("button", { name: "Known" }),
  ).toBeDisabled();
  // The others do not.
  expect(
    within(rowOf("b 42")).getByRole("button", { name: "Known" }),
  ).toBeEnabled();
  await readTimes(2);
  await act(async () => answer(problemList({ new: [problem("a")] })));
  expect(button("Known")).toBeEnabled();
});

test("a failed undo says so and stays", async () => {
  await open(problemList({ ignored: [problem("i", { state: "ignored" })] }));
  const details = group("Ignored").closest("details")!;
  details.open = true;
  fireEvent(details, new Event("toggle"));
  fireEvent.click(button("Stop ignoring"));
  expect(await screen.findByRole("status")).toHaveTextContent(
    "No longer ignored.",
  );
  expect(save).toHaveBeenLastCalledWith("i", "known");
  save.mockRejectedValueOnce("gone");
  fireEvent.click(button("Undo"));
  expect(await screen.findByText("Could not undo: gone")).toBeInTheDocument();
  fireEvent.click(button("Close"));
  expect(screen.queryByRole("status")).toBeNull();
});

test("the toast leaves after ten seconds", async () => {
  await open(problemList({ new: [problem("a")] }));
  vi.useFakeTimers();
  try {
    // Its own act: rendering waits for the end of one.
    await act(async () => {
      fireEvent.click(button("Done"));
    });
    await act(async () => vi.advanceTimersByTimeAsync(9_000));
    expect(screen.getByRole("status")).toBeInTheDocument();
    // The page drawn again does not start them anew.
    act(() => fireEvent.click(screen.getByRole("combobox", { name: "App" })));
    await act(async () => vi.advanceTimersByTimeAsync(1_500));
    expect(screen.queryByRole("status")).toBeNull();
  } finally {
    vi.useRealTimers();
  }
});

test("a link's problem is in view wherever it is", async () => {
  const six = sixApps();
  await open(problemList({ new: six, asked: six[5] }), "p5");
  expect(load).toHaveBeenCalledWith("p5");
  expect(rowOf("p5 42")).toHaveClass("marked");
  expect(rowOf("p0 42")).not.toHaveClass("marked");
  fireEvent.click(button("Show fewer"));
  expect(screen.queryByText(msg("p5 42"))).toBeNull();
});

test("a link opens the closed list its problem is in", async () => {
  const known = problem("k", { state: "known" });
  await open(problemList({ known: [known], asked: known }), "k");
  expect(rowOf("k 42")).toHaveClass("marked");
  expect(rowOf("k 42").closest("details")).toHaveAttribute("open");
});

test("a link's problem that is in no list stands by itself", async () => {
  const done = problem("d", { state: "done", doneAt: minutesAgo(5) });
  await open(problemList({ asked: done }), "d");
  expect(actions(rowOf("d 42"))).toEqual(["Not done"]);
  expect(within(rowOf("d 42")).getByText("done")).toHaveClass("tag");
  // Flat, with its app.
  expect(rowOf("d 42")).toHaveTextContent(/^netraon web1error/);
  fireEvent.click(button("Not done"));
  expect(save).toHaveBeenCalledWith("d", "new");
  await screen.findByRole("status");
  // Only the hub knows where it goes.
  await readTimes(2);
});

test("a link's problem called done stays, by itself", async () => {
  const p = problem("a");
  await open(problemList({ new: [p], asked: p }), "a");
  fireEvent.click(button("Done"));
  expect(await screen.findByText("No new problems")).toBeInTheDocument();
  expect(actions(rowOf("a 42"))).toEqual(["Not done"]);
  notReadAgain();
});

test("a link to a problem that is gone says so", async () => {
  await open(problemList(), "x");
  expect(
    screen.getByText("The problem you followed a link to is gone"),
  ).toBeInTheDocument();
});

test("the answer to another link does not call this one's problem gone", async () => {
  load.mockResolvedValue(problemList());
  const { rerender } = render(<Page />);
  await screen.findByText("No new problems");
  load.mockRejectedValue(new Error("down"));
  rerender(<Page asked="d" />);
  await screen.findByRole("alert");
  expect(screen.queryByText(/is gone/)).toBeNull();
});

test("Undo brings a returned one back as returned", async () => {
  const p = problem("a", { doneAt: minutesAgo(5000) });
  await open(problemList({ new: [p] }));
  fireEvent.click(button("Known"));
  fireEvent.click(await screen.findByRole("button", { name: "Undo" }));
  expect(save).toHaveBeenLastCalledWith("a", "new", {
    doneAt: p.doneAt,
    returnedAt: p.since,
  });
  await waitFor(() => expect(screen.queryByRole("status")).toBeNull());
});

const merged = (over: Partial<Problem> = {}) =>
  problem("g", {
    group: true,
    members: 2,
    template: "login of <*> failed",
    line: "login of amy failed",
    ...over,
  });

test("grouping reloads the list and says how many, Undo ends the group", async () => {
  const changed = vi.fn();
  window.addEventListener("app:problems", changed);
  const one = problem("a", { template: "login of amy failed" });
  await open(problemList({ new: [one, problem("b"), problem("c")] }));
  // One decided on before is still only moved here.
  decide("c 42", "Done");
  await waitFor(() => expect(title()).toBe("2 new problems"));
  expect(load).toHaveBeenCalledTimes(1);
  changed.mockClear();
  choose(rowOf("a 42"), "Group similar…");
  merge.mockResolvedValue({
    id: "g",
    template: "login of <*> failed",
    members: 2,
    state: "new",
  });
  const dialog = within(screen.getByRole("dialog"));
  fireEvent.click(dialog.getByRole("button", { name: "amy" }));
  await dialog.findByText("Matches 2 problems of netra");

  let answer!: (list: ProblemList) => void;
  load.mockReturnValueOnce(new Promise((resolve) => (answer = resolve)));
  fireEvent.click(dialog.getByRole("button", { name: "Group" }));
  expect(await screen.findByText("Grouped 2 problems.")).toBeInTheDocument();
  expect(merge).toHaveBeenLastCalledWith("a", [2], false);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(changed).toHaveBeenCalledTimes(1);
  // It is part of the group, the list does not know yet.
  expect(more(rowOf("a 42"))).toBeDisabled();
  expect(more(rowOf("b 42"))).toBeEnabled();
  await act(async () => answer(problemList({ new: [merged()] })));
  expect(screen.getByText("Group of 2")).toHaveClass("tag");

  load.mockResolvedValue(problemList({ new: [one, problem("b")] }));
  fireEvent.click(button("Undo"));
  expect(ungroup).toHaveBeenCalledExactlyOnceWith("g");
  expect(await screen.findByText(msg("a 42"))).toBeInTheDocument();
  expect(screen.queryByRole("status")).toBeNull();
  expect(changed).toHaveBeenCalledTimes(2);
  window.removeEventListener("app:problems", changed);
});

test("a group that was widened has no Undo", async () => {
  await open(problemList({ new: [merged()] }));
  choose(rowOf("login of amy failed"), "Group similar…");
  merge.mockResolvedValue({
    id: "wide",
    template: "login of <*> <*>",
    members: 3,
    state: "new",
  });
  const dialog = within(screen.getByRole("dialog"));
  fireEvent.click(dialog.getByRole("button", { name: "failed" }));
  await dialog.findByText("Matches 3 problems of netra");
  fireEvent.click(dialog.getByRole("button", { name: "Group" }));
  expect(await screen.findByText("Grouped 3 problems.")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Undo" })).toBeNull();
  await readTimes(2);
});

test("a link to a merged problem leads to its group", async () => {
  await open(
    problemList({ new: [...sixApps(), merged()], asked: merged() }),
    "a",
  );
  expect(rowOf("login of amy failed")).toHaveClass("marked");
  expect(document.querySelectorAll(".marked")).toHaveLength(1);
  expect(screen.queryByText(/is gone/)).toBeNull();
});

test("a link to a merged problem opens the list its group is in", async () => {
  const g = merged({ state: "known" });
  load.mockResolvedValue(problemList({ known: [g] }));
  const { rerender } = render(<Page />);
  await screen.findByText("No new problems");
  // The list from before says nothing about the link yet.
  let answer!: (list: ProblemList) => void;
  load.mockReturnValueOnce(new Promise((resolve) => (answer = resolve)));
  rerender(<Page asked="a" />);
  expect(screen.queryByText(msg("login of amy failed"))).toBeNull();
  expect(screen.queryByText(/is gone/)).toBeNull();
  await act(async () =>
    answer(problemList({ known: [g], askedId: "a", asked: g })),
  );
  expect(rowOf("login of amy failed")).toHaveClass("marked");
  expect(rowOf("login of amy failed").closest("details")).toHaveAttribute(
    "open",
  );
});

test("a merged problem's done group stands by itself", async () => {
  const g = merged({ state: "done", doneAt: minutesAgo(5) });
  await open(problemList({ asked: g }), "a");
  expect(rowOf("login of amy failed")).toHaveClass("marked");
  expect(screen.queryByText(/is gone/)).toBeNull();
});

test("a cancelled grouping changes nothing", async () => {
  await open(problemList({ new: [problem("a")] }));
  choose(rowOf("a 42"), "Group similar…");
  expect(screen.queryByRole("menu")).toBeNull();
  // The dialog gives the focus back to what had it before.
  expect(more(rowOf("a 42"))).toHaveFocus();
  fireEvent.click(button("Cancel"));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(load).toHaveBeenCalledTimes(1);
  expect(more(rowOf("a 42"))).toBeEnabled();
});

test("the menu holds what fits the problem's state", async () => {
  await open(problemList({ new: [problem("b"), merged()] }));
  const labels = (items: HTMLElement[]) => items.map((i) => i.textContent);
  expect(labels(openMenu(rowOf("b 42")))).toEqual(["Group similar…"]);
  fireEvent.keyDown(screen.getByRole("menuitem"), { key: "Escape" });
  expect(labels(openMenu(rowOf("login of amy failed")))).toEqual([
    "Group similar…",
    "Ungroup",
  ]);
});

test("the menu is used by keyboard, Escape and Tab lead back to its button", async () => {
  await open(problemList({ new: [merged()] }));
  const trigger = more(rowOf("login of amy failed"));
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  const [similar, ungroupIt] = openMenu(rowOf("login of amy failed"));
  expect(trigger).toHaveAttribute("aria-expanded", "true");
  expect(similar).toHaveFocus();
  for (const [key, want] of [
    ["ArrowDown", ungroupIt],
    ["ArrowDown", similar],
    ["ArrowUp", ungroupIt],
    ["ArrowUp", similar],
    ["End", ungroupIt],
    ["Home", similar],
    ["x", similar],
  ] as const) {
    fireEvent.keyDown(document.activeElement!, { key });
    expect(want).toHaveFocus();
  }
  for (const key of ["Escape", "Tab"]) {
    if (!screen.queryByRole("menu")) fireEvent.click(trigger);
    fireEvent.keyDown(document.activeElement!, { key });
    expect(screen.queryByRole("menu")).toBeNull();
    expect(trigger).toHaveFocus();
  }
});

test.each([
  { what: "a click elsewhere", go: () => fireEvent.pointerDown(document.body) },
  {
    what: "a scrolled panel",
    go: () => fireEvent.scroll(document.querySelector(".panel")!),
  },
  {
    what: "a resized window",
    go: () => fireEvent(window, new Event("resize")),
  },
  { what: "its button", go: () => fireEvent.click(more(rowOf("a 42"))) },
])("$what closes the menu", async ({ go }) => {
  await open(problemList({ new: [problem("a")] }));
  openMenu(rowOf("a 42"));
  // On the menu itself it stays.
  fireEvent.pointerDown(screen.getByRole("menuitem"));
  expect(screen.getByRole("menu")).toBeInTheDocument();
  go();
  expect(screen.queryByRole("menu")).toBeNull();
});

test.each([
  { what: "below its button", top: 100, want: { top: "142px", left: "820px" } },
  {
    what: "above it at the end",
    top: 720,
    want: { top: "634px", left: "820px" },
  },
  {
    what: "inside the window at its edge",
    top: 100,
    right: 90,
    want: { top: "142px", left: "8px" },
  },
])("the menu stands $what", async ({ top, right = 1000, want }) => {
  await open(problemList({ new: [problem("a")] }));
  const root = document.documentElement;
  const sizes = [
    vi.spyOn(root, "clientWidth", "get").mockReturnValue(1280),
    vi.spyOn(root, "clientHeight", "get").mockReturnValue(768),
    vi
      .spyOn(Element.prototype, "getBoundingClientRect")
      .mockImplementation(function (this: Element) {
        return this.getAttribute("role") === "menu"
          ? new DOMRect(0, 0, 180, 80)
          : new DOMRect(right - 36, top, 36, 36);
      }),
  ];
  try {
    openMenu(rowOf("a 42"));
    const { style } = screen.getByRole("menu");
    expect({ top: style.top, left: style.left }).toEqual(want);
  } finally {
    sizes.forEach((s) => s.mockRestore());
  }
});

test("a line with colour codes shows clean", async () => {
  const line = "\u001b[2m12:00\u001b[0m \u001b[31mERROR\u001b[0m dial failed";
  await open(problemList({ new: [problem("a", { line })] }));
  expect(document.querySelector(".pb-msg")!.textContent).toBe(
    "12:00 ERROR dial failed",
  );
});

test("the list of all groups holds a done one too, Ungroup ends it", async () => {
  const done = merged({
    state: "done",
    level: "warn",
    members: 7,
    doneAt: minutesAgo(5),
    lastSeen: minutesAgo(3),
  });
  const quiet = merged({
    id: "q",
    app: "flow",
    template: "job <*> failed",
    members: 1,
    lastSeen: null,
    line: null,
  });
  await open(problemList({ groups: [quiet, done] }));
  const details = group("Groups").closest("details")!;
  expect(details).not.toHaveAttribute("open");
  expect(details).toHaveTextContent("Groups (2)");
  unfold("Groups");
  const [first, entry] = details.querySelectorAll<HTMLElement>("li");
  expect(first).toHaveTextContent(
    "flowerrornewjob <*> failed1 problem. No line in the last 7 days.",
  );
  expect(within(first).queryByRole("link")).toBeNull();
  expect(entry).toHaveTextContent(
    "netrawarndonelogin of <*> failed7 problems. Last line 3 min ago.",
  );
  expect(within(entry).getByText("done")).toHaveClass("tag");
  expect(
    within(entry).getByRole("link", { name: /login of <\*> failed/ }),
  ).toHaveAttribute("href", "/logs?field=pattern%3Dg&range=7d");

  expect(optionsOf("App")).toEqual(["All apps", "flow", "netra"]);
  pick("App", "netra");
  expect(group("Groups")).toHaveTextContent("Groups (1)");
  expect(first).not.toBeInTheDocument();

  let answer!: (list: ProblemList) => void;
  load.mockReturnValueOnce(new Promise((resolve) => (answer = resolve)));
  const end = within(entry).getByRole("button", { name: "Ungroup" });
  end.focus();
  fireEvent.click(end);
  expect(await screen.findByRole("status")).toHaveTextContent(/^Ungrouped\.$/);
  expect(ungroup).toHaveBeenCalledExactlyOnceWith("g");
  await readTimes(2);
  expect(end).toBeDisabled();
  await act(async () => answer(problemList({ groups: [quiet] })));
  expect(end).not.toBeInTheDocument();
  expect(screen.getByRole("heading", { level: 1 })).toHaveFocus();
});

test("ungrouping from the list of all groups that failed can be tried again", async () => {
  await open(
    problemList({ groups: [merged({ lastSeen: null })], incomplete: true }),
  );
  unfold("Groups");
  // The log store was too slow to say.
  expect(screen.getByText("2 problems.")).toBeInTheDocument();
  expect(screen.getByRole("link")).toHaveAttribute(
    "href",
    "/logs?field=pattern%3Dg&range=7d",
  );
  ungroup.mockRejectedValueOnce(new Error("down"));
  fireEvent.click(button("Ungroup"));
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("Could not save “Ungroup”: down");
  fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
  await screen.findByRole("status");
  expect(ungroup).toHaveBeenCalledTimes(2);
});

test("groups that end wait in both their rows until the list knows", async () => {
  const both = ["a", "b"].map((id) =>
    merged({ id, line: `${id} 42`, template: `${id} <*>` }),
  );
  const list = () =>
    problemList({ new: [...both, problem("c")], groups: both });
  await open(list());
  unfold("Groups");
  const entries = [...document.querySelectorAll<HTMLElement>(".gr")];
  const buttons = (id: string) => [
    ...within(rowOf(`${id} 42`)).getAllByRole("button"),
    ...within(entries["ab".indexOf(id)]).getAllByRole("button"),
  ];
  const end = (id: string) => fireEvent.click(buttons(id).pop()!);
  const expectWaiting = (id: string) => {
    expect(buttons(id)).toHaveLength(5);
    for (const b of buttons(id)) expect(b).toBeDisabled();
  };
  const expectReady = (id: string) => {
    expect(buttons(id)).toHaveLength(5);
    for (const b of buttons(id)) expect(b).toBeEnabled();
  };

  let ended!: () => void;
  ungroup.mockReturnValueOnce(new Promise((resolve) => (ended = resolve)));
  end("a");
  expectWaiting("a");
  expectReady("b");

  // An answer from before the end does not know it either.
  load.mockResolvedValue(list());
  fireEvent.click(button("Refresh"));
  await readTimes(2);
  await waitFor(() => expect(button("Refresh")).not.toHaveClass("busy"));
  expectWaiting("a");

  let answer!: (list: ProblemList) => void;
  load.mockReturnValue(new Promise((resolve) => (answer = resolve)));
  await act(async () => ended());
  await readTimes(3);
  expectWaiting("a");
  expectReady("b");
  end("b");
  await readTimes(4);
  expectWaiting("a");
  expectWaiting("b");
  expect(
    within(rowOf("c 42")).getByRole("button", { name: "Done" }),
  ).toBeEnabled();

  await act(async () => answer(list()));
  expectReady("a");
  expectReady("b");
});

test("a link to a done group leaves the list of all groups closed", async () => {
  const g = merged({ state: "done", doneAt: minutesAgo(5) });
  await open(problemList({ groups: [g], asked: g }), "g");
  expect(rowOf("login of amy failed")).toHaveClass("marked");
  expect(group("Groups").closest("details")).not.toHaveAttribute("open");
});

test("a decision on a group shows in the list of all groups", async () => {
  await open(problemList({ new: [merged()], groups: [merged()] }));
  unfold("Groups");
  decide("login of amy failed", "Done");
  await waitFor(() => expect(title()).toBe("No new problems"));
  const entry = document.querySelector<HTMLElement>(".gr")!;
  expect(within(entry).getByText("done")).toHaveClass("tag");
  notReadAgain();
});

test("a group shows what its lines share and can be ended", async () => {
  await open(problemList({ new: [merged(), problem("b")] }));
  const row = rowOf("login of amy failed");
  expect(within(row).getByText("Group of 2")).toBeInTheDocument();
  expect(row.querySelector(".pb-tpl")).toHaveTextContent("login of <*> failed");
  expect(actions(row)).toEqual(["Known", "Done", "Ignore", "⋯"]);
  expect(rowOf("b 42")).not.toHaveTextContent("Group of");

  ungroup.mockRejectedValueOnce(new Error("no such group"));
  choose(row, "Ungroup");
  const alert = await within(row).findByRole("alert");
  expect(alert).toHaveTextContent("Could not save “Ungroup”: no such group");
  load.mockResolvedValue(problemList({ new: [problem("b")] }));
  fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
  expect(await screen.findByRole("status")).toHaveTextContent(/^Ungrouped\.$/);
  expect(ungroup.mock.calls).toEqual([["g"], ["g"]]);
  await waitFor(() => expect(screen.queryByText("Group of 2")).toBeNull());
  expect(screen.queryByRole("button", { name: "Undo" })).toBeNull();
  expect(screen.getByRole("heading", { level: 1 })).toHaveFocus();
});

test("a decision on a group moves it as a whole, nothing is read again", async () => {
  await open(problemList({ new: [merged(), problem("b")] }));
  decide("login of amy failed", "Ignore");
  await screen.findByText("Ignored (1)");
  unfold("Ignored");
  const row = rowOf("login of amy failed");
  expect(within(row).getByText("Group of 2")).toBeInTheDocument();
  expect(actions(row)).toEqual(["Stop ignoring", "⋯"]);
  notReadAgain();
});

test("a click on a log line leads to its lines, marking its text does not", async () => {
  await open(problemList({ new: [problem("a"), problem("b")] }));
  const link = within(rowOf("a 42")).getByRole("link");
  const path = () => window.location.pathname + window.location.search;
  const before = path();
  const selection = window.getSelection()!;
  try {
    selection.selectAllChildren(link);
    fireEvent.mouseDown(link, { clientX: 10 });
    fireEvent.mouseUp(link, { clientX: 90 });
    fireEvent.click(link, { detail: 1, clientX: 90 });
    expect(path()).toBe(before);
    // A click on text marked before does.
    fireEvent.mouseDown(link, { clientX: 90 });
    fireEvent.mouseUp(link, { clientX: 90 });
    fireEvent.click(link, { detail: 1, clientX: 90 });
    expect(path()).toBe("/logs?field=pattern%3Da&range=7d");
    window.history.replaceState(null, "", before);
    // A new tab stays the browser's: nothing prevents it before the window.
    let prevented: boolean | undefined;
    window.addEventListener(
      "click",
      (e) => {
        prevented = e.defaultPrevented;
        e.preventDefault();
      },
      { once: true },
    );
    fireEvent.click(link, { detail: 1, clientX: 10, ctrlKey: true });
    expect(prevented).toBe(false);
    // Enter on it still does.
    fireEvent.click(link, { detail: 0 });
    expect(path()).toBe("/logs?field=pattern%3Da&range=7d");
    // All of the cell leads there, the buttons beside it do not.
    window.history.replaceState(null, "", before);
    fireEvent.click(rowOf("a 42").querySelector(".pb-facts")!);
    expect(path()).toBe("/logs?field=pattern%3Da&range=7d");
    expect(link).not.toContainElement(more(rowOf("a 42")));
    // Text marked elsewhere is no reason to stay.
    fireEvent.click(within(rowOf("b 42")).getByRole("link"), {
      detail: 1,
      clientX: 90,
    });
    expect(path()).toBe("/logs?field=pattern%3Db&range=7d");
  } finally {
    selection.removeAllRanges();
    window.history.replaceState(null, "", before);
  }
});

test("a log line is no link while the mouse is pressed on it, for marking it", async () => {
  await open(problemList({ new: [problem("a")] }));
  const link = within(rowOf("a 42")).getByRole("link");
  const href = link.getAttribute("href");
  for (const end of ["mouseup", "dragend"]) {
    fireEvent.mouseDown(link);
    // The press takes the focus from another element.
    fireEvent.blur(more(rowOf("a 42")));
    expect(link).not.toHaveAttribute("href");
    fireEvent(link, new Event(end, { bubbles: true }));
    expect(link).toHaveAttribute("href", href);
  }
  fireEvent.mouseDown(link);
  fireEvent.blur(window);
  expect(link).toHaveAttribute("href", href);
  // A new tab needs it.
  fireEvent.mouseDown(link, { button: 1 });
  fireEvent.mouseDown(link, { ctrlKey: true });
  expect(link).toHaveAttribute("href", href);
});

test("a blank line still leads to its lines", async () => {
  const line = `${String.fromCharCode(27)}[0m  `;
  await open(problemList({ noLevel: [problem("a", { line, template: "" })] }));
  unfold("Level unknown");
  expect(screen.getByRole("link", { name: /\(blank line\)/ })).toHaveAttribute(
    "href",
    "/logs?field=pattern%3Da&range=7d",
  );
});

test("a group without its line shows its template once", async () => {
  await open(problemList({ new: [merged({ line: null })] }));
  expect(document.querySelector(".pb-msg")).toHaveTextContent(
    "login of <*> failed",
  );
  expect(document.querySelector(".pb-tpl")).toBeNull();
});

test("problems without their lines can be decided on", async () => {
  const p = problem("a", { line: null, lastSeen: null, count: 50, hits: [] });
  await open(problemList({ new: [p], incomplete: true }));
  expect(screen.getByText(/The log store is slow/)).toBeInTheDocument();
  expect(button("Done")).toBeEnabled();
  expect(screen.queryByText("steady")).toBeNull();
});

test("without counts nothing is said about them", async () => {
  await open(
    problemList({
      new: [problem("a", { count: 0, hits: [] })],
      uncounted: true,
      incomplete: true,
    }),
  );
  expect(rowOf("a 42")).toHaveTextContent("For 50 min. Last 2 min ago.");
  expect(rowOf("a 42")).not.toHaveTextContent("in the last 24 h");
  expect(screen.getByText(/The log store is slow/)).toBeInTheDocument();
});

test("a failed load can be tried again, later ones keep the list", async () => {
  load.mockRejectedValueOnce(new Error("log store unavailable"));
  render(<Page />);
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "Could not load the problems: log store unavailable",
  );
  expect(title()).toBe("Problems");
  load.mockResolvedValue(problemList({ new: [problem("a")] }));
  fireEvent.click(button("Retry"));
  expect(await screen.findByText(msg("a 42"))).toBeInTheDocument();
  load.mockRejectedValueOnce(new Error("down"));
  fireEvent.click(button("Refresh"));
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "down Showing the last data.",
  );
  expect(screen.getByText(msg("a 42"))).toBeInTheDocument();
});
