// What the Hosts page works out about a host's containers: how old each one's
// last log is, which need a look, how they are grouped and ordered.
import type { Container } from "./api/client";
import { defaultRange, ranges } from "./pages/Logs";

const minute = 60_000;
const hour = 60 * minute;
const day = 24 * hour;

export type AgeClass =
  "excluded" | "unreadable" | "never" | "fresh" | "hour" | "day" | "old";

export type Sort = "name" | "last";

// ageClass: what keeps a container's log from being read counts before its age.
export function ageClass(c: Container, now: number): AgeClass {
  if (c.excluded) return "excluded";
  if (c.error !== "") return "unreadable";
  if (c.lastLog === null) return "never";
  const age = now - Date.parse(c.lastLog);
  if (age < 10 * minute) return "fresh";
  if (age < hour) return "hour";
  return age < day ? "day" : "old";
}

export function needsLook(c: Container, now: number): boolean {
  return ["unreadable", "never"].includes(ageClass(c, now));
}

export function isQuiet(c: Container, now: number): boolean {
  return ageClass(c, now) === "old";
}

const byText = (a: string, b: string) => a.localeCompare(b);
const byName = (a: Container, b: Container) => byText(a.name, b.name);

// Behind the classes with an age, which all come first.
const stripRank: Partial<Record<AgeClass, number>> = {
  never: 1,
  unreadable: 2,
  excluded: 3,
};

// logTime is when c last logged, -Infinity where the page shows no age.
function logTime(c: Container, now: number): number {
  return c.lastLog === null || ageClass(c, now) in stripRank
    ? -Infinity
    : Date.parse(c.lastLog);
}

// newestFirst compares two log times; equal ones, -Infinity too, are 0.
const newestFirst = (a: number, b: number) => (a === b ? 0 : b - a);

const byLog = (now: number) => (a: Container, b: Container) =>
  newestFirst(logTime(a, now), logTime(b, now)) || byName(a, b);

// stripOrder: newest log first, then no logs yet, unreadable, excluded.
export function stripOrder(containers: Container[], now: number): Container[] {
  const rank = (c: Container) => stripRank[ageClass(c, now)] ?? 0;
  const byAge = byLog(now);
  return [...containers].sort((a, b) => rank(a) - rank(b) || byAge(a, b));
}

// lookOrder is the containers that need a look, the unreadable ones first.
export function lookOrder(containers: Container[], now: number): Container[] {
  const rank = (c: Container) => (ageClass(c, now) === "unreadable" ? 0 : 1);
  return containers
    .filter((c) => needsLook(c, now))
    .sort((a, b) => rank(a) - rank(b) || byName(a, b));
}

export type Group = {
  // The name prefix its containers share, "" for all the others.
  project: string;
  containers: Container[];
  // The newest log in it, null when none shows an age.
  newest: string | null;
};

const prefixOf = (c: Container) => c.name.split("-")[0];

// groupContainers groups a host's containers by the part of the name before the
// first "-", when at least two share it; the others make up the last group. It
// takes all of a host's containers: a filtered list would lose prefixes.
export function groupContainers(
  containers: Container[],
  sort: Sort,
  now: number,
): Group[] {
  const byPrefix = new Map<string, Container[]>();
  for (const c of containers) {
    const prefix = prefixOf(c);
    byPrefix.set(prefix, [...(byPrefix.get(prefix) ?? []), c]);
  }
  const byProject = new Map<string, Container[]>();
  for (const [prefix, list] of byPrefix) {
    const project = list.length > 1 ? prefix : "";
    byProject.set(project, [...(byProject.get(project) ?? []), ...list]);
  }

  const byAge = byLog(now);
  const groups = [...byProject].map(([project, list]) => {
    const first = list.reduce((a, b) => (byAge(a, b) <= 0 ? a : b));
    const time = logTime(first, now);
    return {
      project,
      containers: list.sort(sort === "last" ? byAge : byName),
      newest: time === -Infinity ? null : first.lastLog,
      time,
    };
  });
  groups.sort(
    (a, b) =>
      Number(a.project === "") - Number(b.project === "") ||
      (sort === "last" ? newestFirst(a.time, b.time) : 0) ||
      byText(a.project, b.project),
  );
  return groups.map(({ project, containers, newest }) => ({
    project,
    containers,
    newest,
  }));
}

// logsRange is the Logs page's range to look for a container's last log in.
// lastLog is when the hub stored the line, that page goes by the line's own
// time: a day earlier at most, as far back as an agent catches up.
export function logsRange(lastLog: string | null, now: number): string {
  if (lastLog === null) return defaultRange;
  const age = now - Date.parse(lastLog) + day;
  const smallest = ranges.find((r) => age <= r.ms);
  return (smallest ?? ranges[ranges.length - 1]).value;
}
