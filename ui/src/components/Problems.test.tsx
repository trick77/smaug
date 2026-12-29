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
import { useLoad } from "../load";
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
  return (
    <Problems
      problems={problems}
      app={app}
      asked={asked}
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
const rowOf = (text: string) => screen.getByText(text).closest("li")!;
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
  expect(row).toHaveTextContent("netraon ark, zenerror");
  expect(row).toHaveTextContent(
    "For 3 h, 1,412 times in the last 24 h, increasing. Last 2 min ago.",
  );
  expect(actions(row)).toEqual(["Known", "Done", "Ignore", "Group similar"]);
  expect(within(row).getByRole("link", { name: "View lines" })).toHaveAttribute(
    "href",
    "/logs?field=pattern%3Ddial&range=7d",
  );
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

test("five first, then all; another app starts short again", async () => {
  await open(
    problemList({
      new: [
        ...Array.from({ length: 6 }, (_, i) => problem(`p${i}`)),
        problem("other", { app: "flow" }),
      ],
    }),
  );
  expect(title()).toBe("7 new problems");
  expect(screen.queryByText("p5 42")).toBeNull();
  fireEvent.click(button("Show all 7"));
  expect(screen.getByText("p5 42")).toBeInTheDocument();
  expect(screen.getByText("other 42")).toBeInTheDocument();

  const app = screen.getByRole("combobox", { name: "App" });
  expect([...app.children].map((o) => o.textContent)).toEqual([
    "All apps",
    "flow",
    "netra",
  ]);
  fireEvent.change(app, { target: { value: "flow" } });
  expect(title()).toBe("1 new problem in flow");
  expect(screen.queryByText("p0 42")).toBeNull();
  fireEvent.change(app, { target: { value: "netra" } });
  expect(screen.queryByText("p5 42")).toBeNull();
  fireEvent.click(button("Show all 6"));
  fireEvent.click(button("Show fewer"));
  expect(screen.queryByText("p5 42")).toBeNull();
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
    ["Known, still going on", "k 42", ["Done", "Ignore", "Group similar"]],
    // Known would change nothing there.
    ["Level unknown", "n 42", ["Done", "Ignore", "Group similar"]],
    ["Ignored", "i 42", ["Stop ignoring", "Group similar"]],
  ] as const) {
    expect(screen.queryByText(line)).toBeNull();
    const details = group(name).closest("details")!;
    details.open = true;
    fireEvent(details, new Event("toggle"));
    expect(actions(rowOf(line))).toEqual(want);
  }
  expect(rowOf("n 42")).toHaveTextContent("no level");
});

test("a decision is saved and moves its row, nothing is read again, Undo takes it back", async () => {
  const changed = vi.fn();
  window.addEventListener("app:problems", changed);
  await open(problemList({ new: [problem("a"), problem("b")] }));
  decide("a 42", "Done");
  expect(save).toHaveBeenCalledExactlyOnceWith("a", "done");
  await waitFor(() => expect(screen.queryByText("a 42")).toBeNull());
  expect(title()).toBe("1 new problem");
  expect(screen.getByRole("status")).toHaveTextContent(
    "Done. You are told if it comes back.",
  );
  expect(changed).toHaveBeenCalledTimes(1);

  fireEvent.click(button("Undo"));
  expect(save).toHaveBeenLastCalledWith("a", "new");
  expect(await screen.findByText("a 42")).toBeInTheDocument();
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
    [
      ...group("Known, still going on")
        .closest("details")!
        .querySelectorAll(".pb-msg"),
    ].map((m) => m.textContent);
  expect(known()).toEqual(["k9 42", "a 42", "k5 42"]);
  expect(actions(rowOf("a 42"))).toEqual(["Done", "Ignore", "Group similar"]);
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
    expect(await screen.findByText("a 42")).toBeInTheDocument();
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
  expect(screen.getByText("a 42")).toBeInTheDocument();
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
    fireEvent.change(screen.getByRole("combobox", { name: "App" }), {
      target: { value: "netra" },
    });
    await act(async () => vi.advanceTimersByTimeAsync(1_500));
    expect(screen.queryByRole("status")).toBeNull();
  } finally {
    vi.useRealTimers();
  }
});

test("a link's problem is in view wherever it is", async () => {
  const six = Array.from({ length: 6 }, (_, i) => problem(`p${i}`));
  await open(problemList({ new: six, asked: six[5] }), "p5");
  expect(load).toHaveBeenCalledWith("p5");
  expect(rowOf("p5 42")).toHaveClass("marked");
  expect(rowOf("p0 42")).not.toHaveClass("marked");
  fireEvent.click(button("Show fewer"));
  expect(screen.queryByText("p5 42")).toBeNull();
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
  fireEvent.click(
    within(rowOf("a 42")).getByRole("button", { name: "Group similar" }),
  );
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
  expect(
    within(rowOf("a 42")).getByRole("button", { name: "Group similar" }),
  ).toBeDisabled();
  expect(
    within(rowOf("b 42")).getByRole("button", { name: "Group similar" }),
  ).toBeEnabled();
  await act(async () => answer(problemList({ new: [merged()] })));
  expect(screen.getByText("Group of 2")).toHaveClass("tag");

  load.mockResolvedValue(problemList({ new: [one, problem("b")] }));
  fireEvent.click(button("Undo"));
  expect(ungroup).toHaveBeenCalledExactlyOnceWith("g");
  expect(await screen.findByText("a 42")).toBeInTheDocument();
  expect(screen.queryByRole("status")).toBeNull();
  expect(changed).toHaveBeenCalledTimes(2);
  window.removeEventListener("app:problems", changed);
});

test("a link to a merged problem leads to its group", async () => {
  const six = Array.from({ length: 6 }, (_, i) => problem(`p${i}`));
  await open(problemList({ new: [...six, merged()], asked: merged() }), "a");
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
  expect(screen.queryByText("login of amy failed")).toBeNull();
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
  fireEvent.click(button("Group similar"));
  fireEvent.click(button("Cancel"));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(load).toHaveBeenCalledTimes(1);
  expect(button("Group similar")).toBeEnabled();
});

test("a group shows what its lines share and can be ended", async () => {
  await open(problemList({ new: [merged(), problem("b")] }));
  const row = rowOf("login of amy failed");
  expect(within(row).getByText("Group of 2")).toBeInTheDocument();
  expect(row.querySelector(".pb-tpl")).toHaveTextContent("login of <*> failed");
  expect(actions(row)).toEqual([
    "Known",
    "Done",
    "Ignore",
    "Group similar",
    "Ungroup",
  ]);
  expect(actions(rowOf("b 42"))).not.toContain("Ungroup");
  expect(rowOf("b 42")).not.toHaveTextContent("Group of");

  ungroup.mockRejectedValueOnce(new Error("no such group"));
  fireEvent.click(button("Ungroup"));
  const alert = await within(row).findByRole("alert");
  expect(alert).toHaveTextContent("Could not save “Ungroup”: no such group");
  load.mockResolvedValue(problemList({ new: [problem("b")] }));
  fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
  expect(await screen.findByRole("status")).toHaveTextContent(/^Ungrouped\.$/);
  expect(ungroup.mock.calls).toEqual([["g"], ["g"]]);
  await waitFor(() => expect(screen.queryByText("Group of 2")).toBeNull());
  expect(screen.queryByRole("button", { name: "Undo" })).toBeNull();
});

test("a decision on a group moves it as a whole, nothing is read again", async () => {
  await open(problemList({ new: [merged(), problem("b")] }));
  decide("login of amy failed", "Ignore");
  await screen.findByText("Ignored (1)");
  unfold("Ignored");
  const row = rowOf("login of amy failed");
  expect(within(row).getByText("Group of 2")).toBeInTheDocument();
  expect(actions(row)).toEqual(["Stop ignoring", "Group similar", "Ungroup"]);
  notReadAgain();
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
  expect(await screen.findByText("a 42")).toBeInTheDocument();
  load.mockRejectedValueOnce(new Error("down"));
  fireEvent.click(button("Refresh"));
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "down Showing the last data.",
  );
  expect(screen.getByText("a 42")).toBeInTheDocument();
});
