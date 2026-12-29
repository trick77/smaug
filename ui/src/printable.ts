// printable mirrors Go's linelevel.Printable (backend/internal/linelevel/level.go):
// it drops a terminal's control sequences (colours) and the other control
// characters except whitespace. A change there belongs here too.
const esc = 0x1b;

export function printable(text: string): string {
  let out = "";
  let kept = 0; // text before it is in out or dropped
  let i = 0;
  while (i < text.length) {
    if (!isDropped(text.charCodeAt(i))) {
      i++;
      continue;
    }
    out += text.slice(kept, i);
    i = controlEnd(text, i);
    kept = i;
  }
  return kept === 0 ? text : out + text.slice(kept);
}

// Go's unicode.IsControl without unicode.IsSpace: \t \n \v \f \r and U+0085 stay.
function isDropped(c: number): boolean {
  const control = c <= 0x1f || (c >= 0x7f && c <= 0x9f);
  const space = (c >= 0x09 && c <= 0x0d) || c === 0x85;
  return control && !space;
}

// controlEnd returns the end of the control sequence (ESC [ … final byte) or
// the single control character at i. A sequence the text ends in goes as a
// whole, of a malformed one only the ESC.
function controlEnd(text: string, i: number): number {
  if (text.charCodeAt(i) !== esc || text[i + 1] !== "[") return i + 1;
  let end = i + 2;
  while (end < text.length && within(text.charCodeAt(end), 0x20, 0x3f)) end++;
  if (end === text.length) return end;
  return within(text.charCodeAt(end), 0x40, 0x7e) ? end + 1 : i + 1;
}

const within = (c: number, from: number, to: number) => c >= from && c <= to;
