import type { ProblemList } from "./api/client";
import { applyDecision } from "./problems";
import { minutesAgo, problem, problemList } from "./test/problems";

const lists = ["new", "known", "noLevel", "ignored"] as const;
const ids = (list: ProblemList) =>
  Object.fromEntries(lists.map((name) => [name, list[name].map((p) => p.id)]));

// One of each, and what stands around them.
const fresh = problem("m", { count: 5 });
const known = problem("k", { state: "known", count: 5 });
const noLevel = problem("n", { level: "", since: minutesAgo(30) });
const ignored = problem("i", { state: "ignored", count: 1 });
const full = () =>
  problemList({
    new: [fresh, problem("other")],
    known: [problem("top", { state: "known", count: 9 }), known],
    noLevel: [noLevel],
    ignored: [ignored],
  });
const before = ids(full());

test.each([
  {
    what: "a new one done",
    row: fresh,
    to: "done",
    want: { new: ["other"] },
  },
  {
    what: "a known one done",
    row: known,
    to: "done",
    want: { known: ["top"] },
  },
  {
    what: "one without a level done",
    row: noLevel,
    to: "done",
    want: { noLevel: [] },
  },
  {
    what: "a new one ignored",
    row: fresh,
    to: "ignored",
    want: { new: ["other"], ignored: ["m", "i"] },
  },
  {
    what: "a known one ignored",
    row: known,
    to: "ignored",
    want: { known: ["top"], ignored: ["k", "i"] },
  },
  {
    what: "one without a level ignored",
    row: noLevel,
    to: "ignored",
    want: { noLevel: [], ignored: ["n", "i"] },
  },
  {
    // As many lines as k: the id decides.
    what: "a new one known",
    row: fresh,
    to: "known",
    want: { new: ["other"], known: ["top", "k", "m"] },
  },
  {
    what: "an ignored one known",
    row: ignored,
    to: "known",
    want: { ignored: [], known: ["top", "k", "i"] },
  },
] as const)("$what", ({ row, to, want }) => {
  const list = full();
  const copy = structuredClone(list);
  const got = applyDecision(list, row, to);
  expect(ids(got)).toEqual({ ...before, ...want });
  for (const name of lists)
    for (const p of got[name]) if (p.id === row.id) expect(p.state).toBe(to);
  // The list it was given stays.
  expect(list).toEqual(copy);
  expect(row.state).not.toBe(to);
});

test.each([
  { what: "newer", since: 10, want: ["x", "n"] },
  { what: "older", since: 90, want: ["n", "x"] },
])(
  "a $what one without a level is listed by its age once known",
  ({ since, want }) => {
    const row = problem("x", {
      state: "ignored",
      level: "",
      since: minutesAgo(since),
    });
    const got = applyDecision(
      problemList({ noLevel: [noLevel], ignored: [row] }),
      row,
      "known",
    );
    expect(ids(got)).toEqual({
      new: [],
      known: [],
      noLevel: want,
      ignored: [],
    });
  },
);

test.each([
  { what: "without a line of late", over: { count: 0 } },
  { what: "without either", over: { level: "", count: 0 } },
  { what: "that is no problem", over: { level: "info" } },
] as const)("a known one $what is listed nowhere", ({ over }) => {
  const row = problem("x", over);
  expect(ids(applyDecision(problemList({ new: [row] }), row, "known"))).toEqual(
    { new: [], known: [], noLevel: [], ignored: [] },
  );
});

test.each(["done", "known", "ignored", "new"] as const)(
  "the one asked for is %s too, another stays",
  (to) => {
    const list = problemList({ asked: fresh });
    expect(applyDecision(list, fresh, to).asked).toEqual({
      ...fresh,
      state: to,
    });
    expect(applyDecision(list, known, to).asked).toBe(fresh);
  },
);

test.each(["done", "known", "ignored", "new"] as const)(
  "a group is %s among the groups too, the others stay",
  (to) => {
    const groups = ["a", "b", "c"].map((id) => problem(id, { group: true }));
    const [a, b, c] = groups;
    const list = problemList({ new: [b], groups });
    expect(applyDecision(list, b, to).groups).toEqual([
      a,
      { ...b, state: to },
      c,
    ]);
    expect(applyDecision(list, fresh, to).groups).toEqual([a, b, c]);
    expect(b.state).toBe("new");
  },
);

test("new moves nothing", () => {
  expect(ids(applyDecision(full(), known, "new"))).toEqual(before);
});
