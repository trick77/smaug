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

// quoteEnd is the end of the quoted text at i, or i.
function quoteEnd(line: string, i: number): number {
  const quote = line[i];
  if (quote !== '"' && quote !== "'") return i;
  const single = quote === "'";
  if (line[i - 1] === "\\" || (single && afterWord(line, i))) return i;
  for (let j = i + 1; j < line.length; j++) {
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
function spacedEnd(line: string, i: number): number {
  const end = quoteEnd(line, i);
  if (end > i || afterWord(line, i)) return end;
  spacedAt.lastIndex = i;
  return i + (spacedAt.exec(line)?.[0].length ?? 0);
}

// gapEnds lists where a <*> that begins at from may end. It stands for one word
// without spaces, but for those inside a quoted text, a time or a duration.
function gapEnds(line: string, from: number): number[] {
  const ends: number[] = [];
  // No space since from.
  let bare = true;
  let i = from;
  while (i < line.length) {
    const spaced = spacedEnd(line, i);
    const stop = Math.max(spaced, i + 1);
    while (i < stop) {
      const char = String.fromCodePoint(line.codePointAt(i)!);
      if (isSpace.test(char)) {
        if (spaced < stop) return ends;
        bare = false;
      }
      i += char.length;
      if (bare || i >= stop) ends.push(i);
    }
  }
  return ends;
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
// way to lay the pieces over the line, or more than one.
function findGaps(
  line: string,
  start: number,
  pieces: string[],
  done: (at: number) => boolean,
): { gaps: Gap[]; end: number } | undefined {
  const res = pieces.map(pieceAt);
  const pieceEnd = (k: number, at: number) => {
    res[k].lastIndex = at;
    return res[k].test(line) ? res[k].lastIndex : -1;
  };
  type Found = { ways: number; gap?: Gap; next: number };
  const known = new Map<string, Found>();
  // How the pieces from k on fit behind a gap that begins at from: the first way
  // found, and whether there is another.
  const walk = (k: number, from: number): Found => {
    const key = `${k} ${from}`;
    const before = known.get(key);
    if (before) return before;
    const found: Found = { ways: 0, next: -1 };
    for (const to of gapEnds(line, from)) {
      const next = pieceEnd(k, to);
      if (next < 0) continue;
      const ways =
        k < pieces.length - 1 ? walk(k + 1, next).ways : Number(done(next));
      if (ways === 0) continue;
      if (found.ways === 0) Object.assign(found, { gap: { from, to }, next });
      found.ways += ways;
      if (found.ways > 1) break;
    }
    known.set(key, found);
    return found;
  };

  const first = pieceEnd(0, start);
  if (first < 0) return undefined;
  if (pieces.length === 1)
    return done(first) ? { gaps: [], end: first } : undefined;
  if (walk(1, first).ways !== 1) return undefined;
  const gaps: Gap[] = [];
  let end = first;
  for (let k = 1; k < pieces.length; k++) {
    const { gap, next } = known.get(`${k} ${end}`)!;
    gaps.push(gap!);
    end = next;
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
