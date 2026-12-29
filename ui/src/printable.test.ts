import { printable } from "./printable";

// The cases of Go's TestPrintable_clean and TestPrintable_control; its invalid
// UTF-8 has no counterpart in a string here.
test.each([
  ["2026-12-24 [32m é\tup\n", "2026-12-24 [32m é\tup\n"],
  ["\x1b[1;38;5;196mred\x1b[m x", "red x"],
  ["\x1b[2K\x1b[?25lup", "up"], // no colours, but the same form
  ["up\x1b", "up"],
  ["up\x1b[32", "up"],
  ["\x1b[3\x1b[0m up", "[3 up"], // malformed: only its ESC goes
  ["a\x00b\x07\x7f c\u009b", "ab c"],
  ["a\tb\r\nc\u0085d", "a\tb\r\nc\u0085d"],
  [
    "\x1b[2m2026-12-28T23:30:35.979895Z\x1b[0m \x1b[31mERROR\x1b[0m obscura::fetch: upstream request failed",
    "2026-12-28T23:30:35.979895Z ERROR obscura::fetch: upstream request failed",
  ],
])("printable(%j) is %j", (text, want) => {
  expect(printable(text)).toBe(want);
});
