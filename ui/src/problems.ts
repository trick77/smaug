// What a decision does to the loaded problems, without asking the hub again.
import type { Problem, ProblemList, ProblemState } from "./api/client";

// The hub's order of what counts the same.
const byId = (a: Problem, b: Problem) =>
  a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
const mostFirst = (a: Problem, b: Problem) => b.count - a.count || byId(a, b);
const latestFirst = (a: Problem, b: Problem) =>
  Date.parse(b.since) - Date.parse(a.since) || byId(a, b);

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
