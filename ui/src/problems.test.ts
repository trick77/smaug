import type { ProblemList } from "./api/client";
import { applyDecision, settleProblems, showAll } from "./problems";
import { minutesAgo, problem, problemList } from "./test/problems";

test("an answer nobody asked for moves no row", () => {
  const a = problem("a");
  const k = problem("k", { state: "known" });
  const before = showAll(
    problemList({ new: [a, problem("b"), problem("c")], known: [k] }),
  );
  const next = problemList({
    new: [problem("x"), problem("c", { count: 9 }), problem("b")],
    known: [problem("a", { state: "known" }), problem("l")],
  });
  const after = settleProblems(before, next);
  expect(after.list.new.map((p) => [p.id, p.count])).toEqual([
    ["a", 3],
    ["b", 3],
    ["c", 9],
  ]);
  expect(after.list.known.map((p) => p.id)).toEqual(["k"]);
  expect([...after.gone]).toEqual([a, k]);
  expect(after.waiting.map((p) => p.id)).toEqual(["x"]);
  expect(after.others.map((p) => p.id)).toEqual(["a", "l"]);

  // One that is back is no longer gone, one that waited in vain is no more.
  const last = settleProblems(after, problemList({ new: [problem("a")] }));
  expect([...last.gone].map((p) => p.id)).toEqual(["b", "c", "k"]);
  expect(last.waiting).toEqual([]);
  expect(last.others).toEqual([]);
});

test("a row keeps its line, its figures change", () => {
  const before = showAll(
    problemList({ new: [problem("a", { line: "short", hosts: ["ark"] })] }),
  );
  const { list } = settleProblems(
    before,
    problemList({
      new: [
        problem("a", {
          line: "one that is much longer",
          hosts: ["ark", "zen"],
          count: 9,
        }),
      ],
    }),
  );
  expect(list.new[0]).toMatchObject({
    line: "short",
    hosts: ["ark"],
    count: 9,
  });
});

test("a slow log store takes nothing from the rows, and adds no note", () => {
  const before = showAll(problemList({ new: [problem("a", { count: 7 })] }));
  const slow = problem("a", { line: "", lastSeen: null, count: 0, hits: [] });
  const after = settleProblems(
    before,
    problemList({ new: [slow], incomplete: true, uncounted: true }),
  );
  expect(after.list.new).toEqual(before.list.new);
  expect(after.list).toMatchObject({ incomplete: false, uncounted: false });
  expect(after.lines).toBe(false);

  // Nor does one that is fast again take the note away: that waits.
  const poor = showAll(problemList({ new: [slow], incomplete: true }));
  const fast = settleProblems(poor, problemList({ new: [problem("a")] }));
  expect(fast.list.incomplete).toBe(true);
  expect(fast.lines).toBe(true);
});

test("the one a link leads to neither goes nor comes by itself", () => {
  const asked = problem("d", { state: "done" });
  const there = showAll(problemList({ askedId: "d", asked }));
  const after = settleProblems(there, problemList({ askedId: "d" }));
  expect(after.list.asked).toBe(asked);
  expect(after.gone.has(asked)).toBe(true);

  const missing = showAll(problemList({ askedId: "d" }));
  expect(
    settleProblems(missing, problemList({ askedId: "d", asked })).list.asked,
  ).toBeNull();
});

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
