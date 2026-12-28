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
  setProblemState,
  type Problem,
  type ProblemList,
} from "../api/client";
import { useLoad } from "../load";
import { minutesAgo, problem, problemList } from "../test/problems";
import { Problems, trendOf } from "./Problems";

vi.mock("../api/client", () => ({
  getProblems: vi.fn(),
  setProblemState: vi.fn(),
}));

const load = vi.mocked(getProblems);
const save = vi.mocked(setProblemState);

beforeEach(() => {
  load.mockReset().mockResolvedValue(problemList());
  save.mockReset().mockResolvedValue(undefined);
});

function Page({ asked = "" }: { asked?: string }) {
  const [app, setApp] = useState("");
  const [tick, setTick] = useState(0);
  const again = () => setTick((t) => t + 1);
  const problems = useLoad(
    useCallback(() => getProblems(asked), [asked]),
    tick,
  );
  return (
    <Problems
      problems={problems}
      app={app}
      asked={asked}
      onApp={setApp}
      onRefresh={again}
      onChanged={again}
    />
  );
}

async function open(list: ProblemList, asked = "") {
  load.mockResolvedValue(list);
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
  expect(actions(row)).toEqual(["Known", "Done", "Ignore"]);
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
    ["Known, still going on", "k 42", ["Done", "Ignore"]],
    // Known would change nothing there.
    ["Level unknown", "n 42", ["Done", "Ignore"]],
    ["Ignored", "i 42", ["Stop ignoring"]],
  ] as const) {
    expect(screen.queryByText(line)).toBeNull();
    const details = group(name).closest("details")!;
    details.open = true;
    fireEvent(details, new Event("toggle"));
    expect(actions(rowOf(line))).toEqual(want);
  }
  expect(rowOf("n 42")).toHaveTextContent("no level");
});

test("a decision is saved, the lists are read again, Undo takes it back", async () => {
  const changed = vi.fn();
  window.addEventListener("app:problems", changed);
  await open(problemList({ new: [problem("a"), problem("b")] }));
  load.mockResolvedValue(problemList({ new: [problem("b")] }));
  fireEvent.click(within(rowOf("a 42")).getByRole("button", { name: "Done" }));
  expect(save).toHaveBeenCalledExactlyOnceWith("a", "done");
  await waitFor(() => expect(screen.queryByText("a 42")).toBeNull());
  expect(title()).toBe("1 new problem");
  expect(screen.getByRole("status")).toHaveTextContent(
    "Done. You are told if it comes back.",
  );
  expect(changed).toHaveBeenCalledTimes(1);

  load.mockResolvedValue(problemList({ new: [problem("a"), problem("b")] }));
  fireEvent.click(button("Undo"));
  expect(save).toHaveBeenLastCalledWith("a", "new");
  expect(await screen.findByText("a 42")).toBeInTheDocument();
  expect(screen.queryByRole("status")).toBeNull();
  expect(changed).toHaveBeenCalledTimes(2);
  window.removeEventListener("app:problems", changed);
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
  expect(load).toHaveBeenCalledTimes(1);
  load.mockResolvedValue(problemList());
  fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
  expect(await screen.findByText("No new problems")).toBeInTheDocument();
  expect(save.mock.calls).toEqual([
    ["a", "ignored"],
    ["a", "ignored"],
  ]);
});

test("the buttons wait until the list knows the decision", async () => {
  await open(problemList({ new: [problem("a"), problem("b")] }));
  let answer!: (list: ProblemList) => void;
  load.mockReturnValueOnce(new Promise((resolve) => (answer = resolve)));
  fireEvent.click(within(rowOf("a 42")).getByRole("button", { name: "Known" }));
  await screen.findByRole("status");
  expect(
    within(rowOf("a 42")).getByRole("button", { name: "Known" }),
  ).toBeDisabled();
  // The others do not.
  expect(
    within(rowOf("b 42")).getByRole("button", { name: "Known" }),
  ).toBeEnabled();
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

test("problems without their lines can be decided on", async () => {
  const p = problem("a", { line: null, lastSeen: null, count: 50, hits: [] });
  await open(problemList({ new: [p], incomplete: true }));
  expect(screen.getByText(/The log store is slow/)).toBeInTheDocument();
  expect(button("Done")).toBeEnabled();
  expect(screen.queryByText("steady")).toBeNull();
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
