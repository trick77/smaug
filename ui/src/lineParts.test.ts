import { lineParts, type LinePart } from "./lineParts";
import pairs from "./test/line-templates.json";

// marked writes the parts as text, all but the fixed words in brackets.
const short = { time: "t", level: "l", var: "v" } as const;
const marked = (parts: LinePart[]) =>
  parts
    .map(({ text, kind }) =>
      kind === "text" ? text : `⟨${short[kind]} ${text}⟩`,
    )
    .join("");
const joined = (parts: LinePart[]) => parts.map((p) => p.text).join("");
const whole = (line: string) => [{ text: line, kind: "text" }];

// ofHub takes apart the hub's line that begins like this.
const ofHub = (begin: string) => {
  const pair = pairs.find((p) => p.line.startsWith(begin))!;
  return lineParts(pair.line, pair.template, false);
};

test.each(pairs)("the parts are the line: $line", ({ line, template }) => {
  const parts = lineParts(line, template, false);
  expect(joined(parts)).toBe(line);
  expect(parts.every((p) => p.text !== "")).toBe(true);
});

test.each([
  "⟨t 2026-12-29T14:36:11Z⟩ ⟨l ERROR⟩ tls.obtain will retry: [media.example.net] acme: error ⟨v 429⟩ urn:ietf:params:acme:error:rateLimited",
  "⟨t 2026-12-29T13:02:40Z⟩ ⟨l WARN⟩ http.log.error dial tcp ⟨v 172.18.0.9:8080⟩: connect: connection refused",
  "import failed: musicbrainz: ⟨v 503⟩ Service Unavailable (release ⟨v 7c1e0d52⟩)",
  "store: write sample: database is locked",
  // What stands before the word is no time.
  '⟨t Dec 29 08:00:03⟩ scheduler.go:⟨v 44⟩ ▶ ERROR [Job ⟨v "sogo_sessions"⟩ (⟨v a1f3c9d2e7b4⟩)] failed: error creating exec: container not running',
  '⟨l level=warning⟩ msg=⟨v "Health check for container 3f9a1c0be4d2 exceeded timeout (30s)"⟩',
  "[⟨t 2026-12-29T09:12:02.319+0100⟩] ⟨l ERR⟩ only.murders.in.the.building.s06e06.dv.hdr.⟨v 2160p⟩.web.h265-cakes.mkv at landof.tv:⟨v 80⟩ Announce error: Unregistered torrent",
  // Only the first of two.
  "⟨t 2026-12-28T23:30:42.950985Z⟩ ⟨l ERROR⟩ obscura::console: ERROR ConsentMode: ConsentManger is not loaded on current page",
  "worker\t⟨v 7⟩  stopped after ⟨v 12⟩ retries \n",
  "could not open ⟨v /var/lib/app/data.db⟩",
  // It fits in two ways.
  "peer 10.0.0.1:80:42 lost",
  'open ⟨v "a: b"⟩: ⟨v 42⟩',
  "scan ⟨v 12⟩ done, no ERROR found",
  'time=⟨t "2026-12-29T08:00:00Z"⟩ ⟨l level=error⟩ msg=⟨v "disk is full"⟩ took ⟨v 5 ms⟩',
  "⟨t 2026/12/29 08:00:00⟩ [error] ⟨v 31⟩#⟨v 31⟩: *⟨v 7⟩ upstream timed out",
])("the hub's line: %s", (want) => {
  const line = want.replace(/⟨. (.*?)⟩/g, "$1");
  expect(marked(ofHub(line))).toBe(want);
});

test("a cut template says nothing about the rest", () => {
  const parts = ofHub("batch 17");
  expect(parts.map((p) => p.kind)).toEqual(["text", "var", "text"]);
  expect(parts[1].text).toBe("17");
  expect(parts[2].text).toMatch(/giving up after 3 tries$/);
  expect(marked(lineParts("job 7 failed: no space", "job <*> fai", true))).toBe(
    "job ⟨v 7⟩ failed: no space",
  );
  // The cut runs through a placeholder, or stands behind one.
  for (const template of [
    "job <*> took <",
    "job <*> took <*",
    "job <*> took <*>",
  ])
    expect(marked(lineParts("job 7 took 5s, 3 more", template, true))).toBe(
      "job ⟨v 7⟩ took 5s, 3 more",
    );
});

test.each([
  {
    what: "another beginning",
    line: "a job 7 failed",
    template: "job <*> failed",
  },
  {
    what: "another end",
    line: "job 7 failed twice",
    template: "job <*> failed",
  },
  { what: "a piece missing", line: "job 7 done", template: "job <*> failed" },
  {
    what: "nothing for a variable",
    line: "job failed",
    template: "job <*>failed",
  },
  { what: "another text", line: "job done", template: "job failed" },
  { what: "the line the hub cut", line: 'said "a b…', template: "said <*>" },
  { what: "two ways", line: "a-1-2", template: "<*>-<*>" },
  // The level belongs to the tint: no guess there either.
  { what: "a level", line: "ERROR job 7", template: "ERROR task <*>" },
])("a line that does not fit stays whole: $what", ({ line, template }) => {
  expect(lineParts(line, template, false)).toEqual(whole(line));
});

test.each([
  ["ERROR: dial failed", "⟨l ERROR⟩: dial failed"],
  ["  [WARN] (dial) failed", "  [⟨l WARN⟩] (dial) failed"],
  ["PANIC", "⟨l PANIC⟩"],
  // A part of a word, small letters, a word before it.
  ["ERRORS were found", "ERRORS were found"],
  ["Error: dial failed", "Error: dial failed"],
  ["dial: ERROR", "dial: ERROR"],
  ["INFO dial", "INFO dial"],
  ["app=x.y level=error msg=ERROR", "app=x.y ⟨l level=error⟩ msg=ERROR"],
  ["level=warn level=error", "⟨l level=warn⟩ level=error"],
  ["the level=error came", "the level=error came"],
  ["sublevel=error", "sublevel=error"],
])("the level is named at the beginning only: %s", (line, want) => {
  expect(marked(lineParts(line, line.trim(), false))).toBe(want);
});

// Many variables with the same text between them, in lines as long as the hub
// sends them. The steps are limited: a line taken apart took few.
describe("a line of many variables", () => {
  const list = (n: number, of: (i: number) => string) =>
    Array.from({ length: n }, (_, i) => of(i)).join(",");
  const ids = (n: number) => `ids ${list(n, (i) => String(1_000_000 + i))}`;
  const idsTemplate = (n: number) => `ids ${list(n, () => "<*>")}`;
  const vars = (parts: LinePart[]) =>
    parts.filter((p) => p.kind === "var").map((p) => p.text);

  test("compact JSON", () => {
    const line = `{${list(60, (i) => `"key${i}":${10_000_000 + i}`)}}`;
    const parts = lineParts(line, `{${list(60, () => "<*>:<*>")}}`, false);
    expect(joined(parts)).toBe(line);
    expect(vars(parts)).toHaveLength(120);
    expect(vars(parts).slice(-2)).toEqual(['"key59"', "10000059"]);
  });

  test("numbers", () => {
    const parts = lineParts(ids(120), idsTemplate(120), false);
    expect(joined(parts)).toBe(ids(120));
    expect(vars(parts)).toHaveLength(120);
  });

  test("numbers, cut by the hub", () => {
    const line = `${ids(130).slice(0, 999)}…`;
    expect(lineParts(line, idsTemplate(120), false)).toEqual(whole(line));
  });

  // It fits, in one way only.
  test("one that takes too many steps stays whole", () => {
    const line = ids(300);
    expect(lineParts(line, idsTemplate(300), true)).toEqual(whole(line));
    expect(lineParts(line, idsTemplate(300), false)).toEqual(whole(line));
  });
});

// By hand after the rule for groups (pattern.Rule): one <*> is one word, and an
// open rule ends in <*>, a no-break space and an ellipsis.
describe("a group's rule", () => {
  const open = "<*>\u00a0…";
  test.each([
    ["login of amy failed", "login of <*> failed", "login of ⟨v amy⟩ failed"],
    ["ERROR a in b", "ERROR <*> in <*>", "⟨l ERROR⟩ ⟨v a⟩ in ⟨v b⟩"],
    [
      "import of x.mkv failed: no such file",
      `import of <*> ${open}`,
      "import of ⟨v x.mkv⟩ ⟨v failed: no such file⟩",
    ],
    [
      "import of x failed: in y failed: z",
      `import of <*> failed: ${open}`,
      "import of ⟨v x⟩ failed: ⟨v in y failed: z⟩",
    ],
    // Whatever follows may be nothing.
    ["import of x", `import of <*> ${open}`, "import of ⟨v x⟩"],
    ["job a stopped", `job <*> stopped ${open}`, "job ⟨v a⟩ stopped"],
    // The mask's variables keep their spaces.
    [
      'Dec 29 08:00:03 user "a b" gone',
      "<*> user <*> <*>",
      '⟨t Dec 29 08:00:03⟩ user ⟨v "a b"⟩ ⟨v gone⟩',
    ],
  ])("%s", (line, template, want) => {
    const parts = lineParts(line, template, template.endsWith(open));
    expect(marked(parts)).toBe(want);
    expect(joined(parts)).toBe(line);
  });

  test("two words for one stay whole", () => {
    const line = "login of amy bob failed";
    expect(lineParts(line, "login of <*> failed", false)).toEqual(whole(line));
    const other = "job a stoppedx now";
    expect(lineParts(other, `job <*> stopped ${open}`, true)).toEqual(
      whole(other),
    );
  });
});
