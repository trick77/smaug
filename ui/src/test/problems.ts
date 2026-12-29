// Problems for tests.
import type { Problem, ProblemList } from "../api/client";

export const minutesAgo = (n: number) =>
  new Date(Date.now() - (n + 0.5) * 60_000).toISOString();

export function problem(id: string, over: Partial<Problem> = {}): Problem {
  return {
    id,
    state: "new",
    app: "netra",
    hosts: ["web1"],
    level: "error",
    template: `${id} <*>`,
    line: `${id} 42`,
    lastSeen: minutesAgo(2),
    since: minutesAgo(50),
    doneAt: null,
    count: 3,
    hits: [...Array<number>(47).fill(0), 3],
    group: false,
    members: 0,
    cut: false,
    ...over,
  };
}

export const problemList = (over: Partial<ProblemList> = {}): ProblemList => ({
  new: [],
  known: [],
  noLevel: [],
  ignored: [],
  groups: [],
  askedId: "",
  asked: null,
  truncated: false,
  incomplete: false,
  uncounted: false,
  ...over,
});
