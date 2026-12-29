// What a decision does to the loaded problems, without asking the hub again.
import type { Problem, ProblemList, ProblemState } from "./api/client";

// The hub's order of what counts the same.
const byId = (a: Problem, b: Problem) =>
  a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
const mostFirst = (a: Problem, b: Problem) => b.count - a.count || byId(a, b);
const latestFirst = (a: Problem, b: Problem) =>
  Date.parse(b.since) - Date.parse(a.since) || byId(a, b);

// ShownProblems is what stands on the page. Rows must not move under the
// pointer, so an answer nobody asked for adds and drops none and leaves each as
// high as it is.
export type ShownProblems = {
  list: ProblemList;
  // The rows the hub no longer has in their list, as they were: they keep
  // their place.
  gone: ReadonlySet<Problem>;
  // New ones that are not in list yet.
  waiting: Problem[];
  // Those that are not in one of the other lists yet.
  others: Problem[];
  // The log store was slow for list, and is no longer: the lines are there.
  lines: boolean;
};

export const showAll = (list: ProblemList): ShownProblems => ({
  list,
  gone: new Set(),
  waiting: [],
  others: [],
  lines: false,
});

// settleProblems brings next into what is shown.
export function settleProblems(
  { list }: ShownProblems,
  next: ProblemList,
): ShownProblems {
  const gone = new Set<Problem>();
  // inPlace is p in old's row: its figures change, but not what can wrap to
  // another number of lines, nor what a slow log store left out.
  const inPlace = (old: Problem, p: Problem): Problem => ({
    ...p,
    template: old.template,
    line: old.line,
    cut: old.cut,
    hosts: old.hosts,
    lastSeen: old.lastSeen && (p.lastSeen ?? old.lastSeen),
    count: next.uncounted ? old.count : p.count,
    hits: next.uncounted || (next.incomplete && !p.line) ? old.hits : p.hits,
  });
  const settle = (rows: Problem[], now: Problem[]) => {
    const left = new Map(now.map((p) => [p.id, p]));
    const kept = rows.map((old) => {
      const p = left.get(old.id);
      // One that was done and came back meanwhile is another row.
      if (p && p.doneAt === old.doneAt) {
        left.delete(old.id);
        return inPlace(old, p);
      }
      gone.add(old);
      return old;
    });
    return { kept, added: [...left.values()] };
  };
  const fresh = settle(list.new, next.new);
  const known = settle(list.known, next.known);
  const noLevel = settle(list.noLevel, next.noLevel);
  const ignored = settle(list.ignored, next.ignored);
  const groups = settle(list.groups, next.groups);

  let { asked } = list;
  if (asked) {
    const now = next.asked;
    if (now?.id === asked.id && now.state === asked.state)
      asked = inPlace(asked, now);
    else gone.add(asked);
  }
  return {
    list: {
      new: fresh.kept,
      known: known.kept,
      noLevel: noLevel.kept,
      ignored: ignored.kept,
      groups: groups.kept,
      askedId: list.askedId,
      asked,
      // They stand for the notes about the rows shown.
      truncated: list.truncated,
      incomplete: list.incomplete,
      uncounted: list.uncounted && next.uncounted,
    },
    gone,
    waiting: fresh.added,
    others: [known, noLevel, ignored, groups].flatMap(({ added }) => added),
    lines: list.incomplete && !next.incomplete,
  };
}

// applyDecision is the list as the hub answers it after the decision: problems()
// in backend/internal/httpapi/problems.go sorts them the same way. "new" moves
// nothing, only the hub knows where such a one goes. A group stays where it is
// among the groups.
export function applyDecision(
  list: ProblemList,
  problem: Problem,
  to: ProblemState,
): ProblemList {
  const asked =
    list.asked?.id === problem.id ? { ...list.asked, state: to } : list.asked;
  const groups = list.groups.map((p) =>
    p.id === problem.id ? { ...p, state: to } : p,
  );
  if (to === "new") return { ...list, asked, groups };

  const others = (rows: Problem[]) => rows.filter((p) => p.id !== problem.id);
  const next = {
    ...list,
    new: others(list.new),
    known: others(list.known),
    noLevel: others(list.noLevel),
    ignored: others(list.ignored),
    asked,
    groups,
  };
  const row = { ...problem, state: to };
  if (to === "ignored") next.ignored.unshift(row);
  // Known ones are listed only while they go on.
  if (to === "known" && problem.count > 0) {
    if (problem.level === "error" || problem.level === "warn")
      next.known = [...next.known, row].sort(mostFirst);
    else if (!problem.level)
      next.noLevel = [...next.noLevel, row].sort(latestFirst);
  }
  return next;
}
