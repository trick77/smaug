// lineParts takes a log line apart by its problem's template, for its colours
// only: the level is Problem.level, never the word found here. What a <*> may
// stand for mirrors Go's pattern.Mask (backend/internal/pattern/pattern.go);
// src/test/line-templates.json holds what that makes of real lines.

export type LinePart = {
  text: string;
  kind: "time" | "level" | "var" | "text";
};

const placeholder = "<*>";
// The last word of a group's open rule, pattern.AnyRest: whatever follows, or
// nothing.
const anyRest = `${placeholder}\u00a0…`;
// From here on Mask may have cut the template: pattern.MaxTemplate less the
// bytes of a rune.
const fullBytes = 512 - 4;

// As Go's unicode.IsSpace.
const space = "\\p{White_Space}";
const notWord = "(?![\\p{L}\\p{Nd}_])";
const zone = "(?:[.,]\\d+)?(?:[Zz]| ?[+-]\\d{2}:?\\d{2})?(?: UTC)?";
const clockSeconds = `\\d{1,2}:\\d{2}:\\d{2}${zone}`;
const time =
  `(?:(?:\\d{4}-\\d{2}-\\d{2}|\\d{4}/\\d{2}/\\d{2})(?:(?:[Tt]| +)\\d{2}:\\d{2}(?::\\d{2})?${zone})?` +
  `|${clockSeconds}` +
  `|(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) +\\d{1,2} +${clockSeconds})${notWord}`;
const duration = `\\d+(?:\\.\\d+)? (?:ns|us|µs|μs|ms|s|m|h)${notWord}`;

const isSpace = new RegExp(`^${space}`, "u");
// The same for a code point; printable ASCII needs no regexp.
const isSpaceChar = (char: number) =>
  char <= 0x20 || char >= 0x7f
    ? isSpace.test(String.fromCodePoint(char))
    : false;
const leading = new RegExp(`^${space}*`, "u");
const trailing = new RegExp(`${space}*$`, "u");
const endsInWord = /[\p{L}\p{Nd}_]$/u;
const startsWithWord = /^[\p{L}\p{Nd}_]/u;
// A letter may be two units long.
const afterWord = (line: string, i: number) =>
  endsInWord.test(line.slice(Math.max(0, i - 2), i));
// logfmt quotes its time.
const isTime = new RegExp(`^(?:${time}|"${time}")$`, "u");
const spacedAt = new RegExp(`${time}|${duration}`, "uy");

// How many steps one line may take: characters read and ends tried. A count, not
// a time: the same line always looks the same.
const maxSteps = 200_000;
type Work = { steps: number };

// quoteEnd is the end of the quoted text at i, or i.
function quoteEnd(line: string, i: number, work: Work): number {
  const quote = line[i];
  if (quote !== '"' && quote !== "'") return i;
  const single = quote === "'";
  if (line[i - 1] === "\\" || (single && afterWord(line, i))) return i;
  for (let j = i + 1; j < line.length; j++) {
    work.steps++;
    if (line[j] === "\\") j++;
    else if (
      line[j] === quote &&
      !(single && startsWithWord.test(line.slice(j + 1, j + 3)))
    )
      return j + 1;
  }
  return i;
}

// spacedEnd is the end of a variable at i that may hold spaces, or i.
function spacedEnd(line: string, i: number, work: Work): number {
  const end = quoteEnd(line, i, work);
  if (end > i || afterWord(line, i)) return end;
  spacedAt.lastIndex = i;
  return i + (spacedAt.exec(line)?.[0].length ?? 0);
}

// A place inside a gap: twice its offset, plus 1 with a space before it.
type Place = number;
// Where the gap may end next, and the place it goes on from; -1 for none.
type Step = { ends: number[]; next: Place };

// stepAt goes on with a gap at a place. A <*> stands for one word without
// spaces, but for those inside a quoted text, a time or a duration.
function stepAt(line: string, place: Place, work: Work): Step {
  const ends: number[] = [];
  let i = place >> 1;
  if (i >= line.length) return { ends, next: -1 };
  let bare = place % 2 === 0;
  const spaced = spacedEnd(line, i, work);
  const stop = Math.max(spaced, i + 1);
  while (i < stop) {
    work.steps++;
    const char = line.codePointAt(i)!;
    if (isSpaceChar(char)) {
      if (spaced < stop) return { ends, next: -1 };
      bare = false;
    }
    i += char > 0xffff ? 2 : 1;
    if (bare || i >= stop) ends.push(i);
  }
  return { ends, next: 2 * i + Number(!bare) };
}

// A fixed piece of a template; a space in it stands for any run of them.
const pieceAt = (piece: string) =>
  new RegExp(
    piece
      .replace(/[\\^$.*+?()[\]{}|/]/g, "\\$&")
      .split(" ")
      .join(`${space}+`),
    "uy",
  );

type Gap = { from: number; to: number };

// findGaps finds what the <*> between the pieces stand for, from start on, and
// where the last piece ends, which has to be done. undefined when there is no
// way to lay the pieces over the line, or more than one, or when it takes more
// than maxSteps to tell.
function findGaps(
  line: string,
  start: number,
  pieces: string[],
  done: (at: number) => boolean,
): { gaps: Gap[]; end: number } | undefined {
  const work: Work = { steps: 0 };
  const res = pieces.map(pieceAt);
  const pieceEnd = (k: number, at: number) => {
    const piece = pieces[k];
    work.steps++;
    // Most ends fail at the first character: no regexp for them.
    if (piece !== "" && piece[0] !== " " && piece[0] !== line[at]) return -1;
    work.steps += piece.length;
    res[k].lastIndex = at;
    return res[k].test(line) ? res[k].lastIndex : -1;
  };
  const places = 2 * line.length + 2;
  const steps = new Array<Step | undefined>(places);
  // The one way found: where the gap ends and the piece behind it.
  type Way = { to: number; next: number };
  type Found = Way | "none" | "many";
  const known: (Found | undefined)[][] = [];
  // How the pieces from k on fit when the gap before them ends at one of ends.
  const tried = (k: number, ends: number[]): Found => {
    let found: Found = "none";
    for (const to of ends) {
      const next = pieceEnd(k, to);
      if (next < 0) continue;
      if (k < pieces.length - 1) {
        const rest = walk(k + 1, next);
        if (rest === "many") return rest;
        if (rest === "none") continue;
      } else if (!done(next)) continue;
      if (found !== "none") return "many";
      found = { to, next };
    }
    return found;
  };
  // The same for a gap that begins at from. Gaps run through the same places:
  // what is known of one holds for all, so each is looked at once per piece.
  const walk = (k: number, from: number): Found => {
    const row = (known[k] ??= new Array<Found | undefined>(places));
    const path: Place[] = [];
    const own: Found[] = [];
    let found: Found = "none";
    let place: Place = 2 * from;
    while (place >= 0) {
      const before = row[place];
      if (before || work.steps++ > maxSteps) {
        found = before ?? "many";
        break;
      }
      const step = (steps[place] ??= stepAt(line, place, work));
      const here = tried(k, step.ends);
      path.push(place);
      own.push(here);
      if (here === "many") break;
      place = step.next;
    }
    for (let i = path.length - 1; i >= 0; i--) {
      if (own[i] !== "none") found = found === "none" ? own[i] : "many";
      row[path[i]] = found;
    }
    return found;
  };

  const first = pieceEnd(0, start);
  if (first < 0) return undefined;
  if (pieces.length === 1)
    return done(first) ? { gaps: [], end: first } : undefined;
  walk(1, first);
  if (work.steps > maxSteps) return undefined;
  const gaps: Gap[] = [];
  let end = first;
  for (let k = 1; k < pieces.length; k++) {
    const found = known[k][2 * end];
    if (typeof found !== "object") return undefined;
    gaps.push({ from: end, to: found.to });
    end = found.next;
  }
  return { gaps, end };
}

const levelWord =
  /^(?:ERR|ERROR|WARN|WARNING|FATAL|CRIT|CRITICAL|PANIC)(?![\p{L}\p{Nd}_])/u;
const levelField =
  /^\s*(?:[\w.-]+=(?:"(?:\\.|[^"\\])*"|[^\s"]*)\s+)*?(level=[A-Za-z]+)(?!\S)/;

// levelOf finds where the line names its level: a word at its beginning, or a
// field there.
function levelOf(line: string, parts: LinePart[]): Gap | undefined {
  let at = 0;
  for (const { text, kind } of parts) {
    if (kind === "text") {
      const before = /^[\s()[\]{}<>]*/.exec(text)![0].length;
      const word = levelWord.exec(text.slice(before))?.[0];
      if (word) return { from: at + before, to: at + before + word.length };
      if (before < text.length) break;
    } else if (kind !== "time") break;
    at += text.length;
  }
  const field = levelField.exec(line);
  return field
    ? { from: field[0].length - field[1].length, to: field[0].length }
    : undefined;
}

// withLevel sets the line's level apart, when it stands in the fixed text.
function withLevel(line: string, parts: LinePart[]): LinePart[] {
  const level = levelOf(line, parts);
  let at = 0;
  return parts.flatMap((part): LinePart[] => {
    const from = at;
    at += part.text.length;
    if (!level || part.kind !== "text" || level.from < from || level.to > at)
      return [part];
    return [
      { text: line.slice(from, level.from), kind: "text" },
      { text: line.slice(level.from, level.to), kind: "level" },
      { text: line.slice(level.to, at), kind: "text" },
    ];
  });
}

// lineParts takes line, as printable leaves it, apart. The parts joined are the
// line. One that does not fit its template, or fits in more than one way, stays
// whole: no guessing.
export function lineParts(
  line: string,
  template: string,
  cut: boolean,
): LinePart[] {
  const start = leading.exec(line)![0].length;
  const lineEnd = trailing.exec(line)!.index;
  const open = template.endsWith(` ${anyRest}`);
  const full =
    !open && (cut || new TextEncoder().encode(template).length >= fullBytes);

  let fixed = template;
  let done = (at: number) => at === lineEnd;
  if (open) {
    fixed = template.slice(0, -anyRest.length - 1);
    done = (at) => at === lineEnd || isSpace.test(line.slice(at));
  } else if (full) {
    // A <*> at the cut, whole or not: nobody knows where it ends in the line.
    fixed = template.replace(/(?:<\*>)?(?:<\*?)?$/, "");
    done = () => true;
  }

  const found = findGaps(line, start, fixed.split(placeholder), done);
  if (!found) return [{ text: line, kind: "text" }];
  const { gaps } = found;
  if (open) {
    const from = found.end + leading.exec(line.slice(found.end))![0].length;
    if (from < lineEnd) gaps.push({ from, to: lineEnd });
  }
  const parts: LinePart[] = [];
  let at = 0;
  for (const { from, to } of gaps) {
    const text = line.slice(from, to);
    parts.push(
      { text: line.slice(at, from), kind: "text" },
      { text, kind: isTime.test(text) ? "time" : "var" },
    );
    at = to;
  }
  parts.push({ text: line.slice(at), kind: "text" });
  return withLevel(line, parts).filter((p) => p.text !== "");
}
