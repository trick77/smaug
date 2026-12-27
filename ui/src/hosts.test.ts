import type { Container } from "./api/client";
import {
  ageClass,
  groupContainers,
  isQuiet,
  logsRange,
  lookOrder,
  needsLook,
  stripOrder,
} from "./hosts";

const now = Date.parse("2026-12-27T14:30:00Z");
const min = 60_000;
const hour = 60 * min;
const day = 24 * hour;
const at = (ago: number) => new Date(now - ago).toISOString();

// A container that last logged ago milliseconds ago, null for never.
function c(
  name: string,
  ago: number | null,
  over: Partial<Container> = {},
): Container {
  return {
    runtime: "docker",
    name,
    image: "",
    id: `id-${name}`,
    excluded: false,
    error: "",
    lastLog: ago === null ? null : at(ago),
    ...over,
  };
}
const names = (list: Container[]) => list.map((x) => x.name);

test("ageClass", () => {
  const of = (ago: number | null, over?: Partial<Container>) =>
    ageClass(c("a", ago, over), now);
  expect(of(0, { excluded: true, error: "no" })).toBe("excluded");
  expect(of(0, { error: "no" })).toBe("unreadable");
  expect(of(null, { error: "no" })).toBe("unreadable");
  expect(of(null)).toBe("never");
  // The hub's clock may be ahead of the browser's.
  expect(of(-min)).toBe("fresh");
  expect(of(10 * min - 1)).toBe("fresh");
  expect(of(10 * min)).toBe("hour");
  expect(of(hour)).toBe("day");
  expect(of(day - 1)).toBe("day");
  expect(of(day)).toBe("old");
});

const mixed = [
  c("off", 0, { excluded: true }),
  c("old", 2 * day),
  c("z-err", 0, { error: "no" }),
  c("never", null),
  c("new", 0),
  c("a-err", null, { error: "no" }),
  c("mid", hour),
];

test("what needs a look and what is quiet", () => {
  expect(names(mixed.filter((x) => needsLook(x, now)))).toEqual([
    "z-err",
    "never",
    "a-err",
  ]);
  expect(names(mixed.filter((x) => isQuiet(x, now)))).toEqual(["old"]);
  expect(names(lookOrder(mixed, now))).toEqual(["a-err", "z-err", "never"]);
});

test("the strip runs from the newest log to the excluded", () => {
  expect(names(stripOrder(mixed, now))).toEqual([
    "new",
    "mid",
    "old",
    "never",
    "a-err",
    "z-err",
    "off",
  ]);
});

const stack = [
  c("traefik", 0),
  c("gokapi", 3 * day),
  c("loom-web-1", hour),
  c("authelia-redis", 5 * hour),
  c("loom-db-1", 4 * min),
  c("it-tools", null),
  c("authelia", 6 * hour),
  c("dead-b", null),
  c("dead-a", 0, { excluded: true }),
];
const shape = (sort: "name" | "last") =>
  groupContainers(stack, sort, now).map((g) => [
    g.project,
    names(g.containers),
    g.newest,
  ]);

test("containers are grouped by a prefix at least two share", () => {
  expect(shape("name")).toEqual([
    ["authelia", ["authelia", "authelia-redis"], at(5 * hour)],
    ["dead", ["dead-a", "dead-b"], null],
    ["loom", ["loom-db-1", "loom-web-1"], at(4 * min)],
    ["", ["gokapi", "it-tools", "traefik"], at(0)],
  ]);
});

test("by last log the newest come first, the others stay last", () => {
  expect(shape("last")).toEqual([
    ["loom", ["loom-db-1", "loom-web-1"], at(4 * min)],
    ["authelia", ["authelia-redis", "authelia"], at(5 * hour)],
    ["dead", ["dead-a", "dead-b"], null],
    ["", ["traefik", "gokapi", "it-tools"], at(0)],
  ]);
});

test("logsRange holds a line a day older than when it was stored", () => {
  // The hub's clock may be ahead of the browser's.
  expect(logsRange(at(-min), now)).toBe("24h");
  expect(logsRange(at(0), now)).toBe("24h");
  expect(logsRange(at(min), now)).toBe("7d");
  expect(logsRange(at(5 * hour), now)).toBe("7d");
  expect(logsRange(at(6 * day), now)).toBe("7d");
  expect(logsRange(at(40 * day), now)).toBe("7d");
  expect(logsRange(null, now)).toBe("1h");
});
