import { act, fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";

import { optionsOf, pick } from "../test/combobox";
import { Combobox, narrow } from "./Combobox";

const names = [
  "authentik-server",
  "caddy",
  "docker.service",
  "netra",
  "relume-sys",
  "systemd",
  "systemd-resolved",
  "unsystematic",
];
const toOptions = (list: string[]) => list.map((n) => ({ value: n, label: n }));

const onChange = vi.fn();

function Field({ start = "", list = names }) {
  const [value, setValue] = useState(start);
  return (
    <form onSubmit={onSubmit}>
      <Combobox
        label="App"
        value={value}
        all="All apps"
        options={toOptions(list)}
        onChange={(v) => {
          onChange(v);
          setValue(v);
        }}
      />
      <button type="submit">Search</button>
    </form>
  );
}
const onSubmit = vi.fn((e: { preventDefault: () => void }) =>
  e.preventDefault(),
);

beforeEach(() => {
  onChange.mockClear();
  onSubmit.mockClear();
});

const field = () => screen.getByRole<HTMLInputElement>("combobox");
const listed = () => screen.getAllByRole("option").map((o) => o.textContent);
const type = (value: string) =>
  fireEvent.change(field(), { target: { value } });
const press = (key: string) => fireEvent.keyDown(field(), { key });
// The option the keys are at, as a screen reader is told.
const active = () =>
  document.getElementById(field().getAttribute("aria-activedescendant")!)!
    .textContent;

test("names that begin with the text come first, then words that do", () => {
  const found = narrow(toOptions(names), "SYS");
  expect(found.map((h) => [h.value, h.at])).toEqual([
    ["systemd", 0],
    ["systemd-resolved", 0],
    ["relume-sys", 7],
    ["unsystematic", 2],
  ]);
  // The word's beginning counts, though the text stands before it too.
  expect(narrow(toOptions(["mysys-sys"]), "sys")[0]).toMatchObject({ at: 6 });
  expect(narrow(toOptions(names), "nope")).toEqual([]);
});

test("the focus opens all options, typing narrows and marks them", () => {
  render(<Field />);
  expect(field()).toHaveValue("All apps");
  expect(field()).toHaveAttribute("aria-expanded", "false");
  act(() => field().focus());
  expect(field()).toHaveAttribute("aria-expanded", "true");
  expect(field()).toHaveAttribute(
    "aria-controls",
    screen.getByRole("listbox", { name: "App" }).id,
  );
  expect(listed()).toEqual(["All apps", ...names]);
  expect(screen.getByRole("option", { selected: true })).toHaveTextContent(
    "All apps",
  );
  // What is typed replaces the name.
  expect(field().selectionEnd! - field().selectionStart!).toBe(8);

  type("sys");
  expect(listed()).toEqual([
    "systemd",
    "systemd-resolved",
    "relume-sys",
    "unsystematic",
  ]);
  expect(document.querySelectorAll(".combo-list mark")).toHaveLength(4);
  expect(document.querySelector(".combo-list mark")).toHaveTextContent("sys");
  type("");
  expect(listed()).toEqual(["All apps", ...names]);
  type("zzz");
  expect(listed()).toEqual(["Nothing matches “zzz”"]);
  press("Enter");
  expect(onChange).not.toHaveBeenCalled();
});

test("the arrows move, Enter takes and does not send the form", () => {
  render(<Field />);
  press("ArrowDown");
  expect(active()).toBe("All apps");
  press("ArrowDown");
  expect(active()).toBe("authentik-server");
  press("ArrowUp");
  press("ArrowUp");
  expect(active()).toBe("unsystematic");
  type("systemd");
  expect(active()).toBe("systemd");
  press("ArrowDown");
  // fireEvent answers whether nobody stopped the key's own effect.
  expect(press("Enter")).toBe(false);
  expect(onChange).toHaveBeenCalledExactlyOnceWith("systemd-resolved");
  expect(field()).toHaveValue("systemd-resolved");
  expect(field()).toHaveClass("on");
  expect(screen.queryByRole("listbox")).toBeNull();
  // Closed too.
  expect(press("Enter")).toBe(false);

  // It opens at what is chosen; choosing that again is no change.
  press("ArrowDown");
  expect(active()).toBe("systemd-resolved");
  press("Enter");
  expect(onChange).toHaveBeenCalledTimes(1);
});

test("Escape and leaving the field bring the value back", () => {
  render(<Field start="netra" />);
  act(() => field().focus());
  type("cad");
  press("Escape");
  expect(field()).toHaveValue("netra");
  expect(screen.queryByRole("listbox")).toBeNull();
  type("cad");
  act(() => field().blur());
  expect(field()).toHaveValue("netra");
  expect(screen.queryByRole("listbox")).toBeNull();
  expect(onChange).not.toHaveBeenCalled();
});

test("back in the window, the field does not open by itself", () => {
  render(<Field />);
  act(() => field().focus());
  // The window's own loss of focus leaves the active element.
  fireEvent.blur(field());
  expect(screen.queryByRole("listbox")).toBeNull();
  fireEvent.focus(field());
  expect(screen.queryByRole("listbox")).toBeNull();
  fireEvent.click(field());
  expect(screen.getByRole("listbox")).toBeInTheDocument();
});

test("an option is taken by a click, the first one takes the choice back", () => {
  render(<Field start="netra" />);
  fireEvent.click(field());
  const caddy = screen.getByRole("option", { name: "caddy" });
  // The field keeps the focus.
  expect(fireEvent.mouseDown(caddy)).toBe(false);
  fireEvent.mouseMove(caddy);
  expect(active()).toBe("caddy");
  fireEvent.click(caddy);
  expect(onChange).toHaveBeenLastCalledWith("caddy");
  pick("App", "");
  expect(onChange).toHaveBeenLastCalledWith("");
  expect(field()).toHaveValue("All apps");
  expect(field()).not.toHaveClass("on");
});

test("what is typed after Enter or Escape replaces the name", () => {
  render(<Field />);
  const selected = () =>
    field().value.slice(field().selectionStart!, field().selectionEnd!);
  act(() => field().focus());
  type("net");
  press("Enter");
  expect(field()).toHaveValue("netra");
  expect(selected()).toBe("netra");
  type("fl");
  press("Escape");
  expect(field()).toHaveValue("netra");
  expect(selected()).toBe("netra");
});

test("options that change while the list is open leave the keys where they are", () => {
  const { rerender } = render(<Field />);
  press("ArrowDown");
  press("ArrowUp");
  press("ArrowUp");
  expect(active()).toBe("systemd-resolved");
  rerender(<Field list={["aaa", ...names]} />);
  expect(active()).toBe("systemd-resolved");
  // One that went leads back to the start.
  rerender(<Field list={["aaa"]} />);
  expect(active()).toBe("All apps");
  expect(optionsOf("App")).toEqual(["All apps", "aaa"]);
});

test("the list stands below its field, as wide at least, and follows it", () => {
  const root = document.documentElement;
  let top = 100;
  const spies = [
    vi.spyOn(root, "clientWidth", "get").mockReturnValue(1280),
    vi.spyOn(root, "clientHeight", "get").mockReturnValue(768),
    vi
      .spyOn(Element.prototype, "getBoundingClientRect")
      .mockImplementation(function (this: Element) {
        return this.getAttribute("role") === "listbox"
          ? new DOMRect(0, 0, 200, 300)
          : new DOMRect(40, top, 148, 44);
      }),
  ];
  try {
    render(<Field />);
    fireEvent.click(field());
    const { style } = screen.getByRole("listbox");
    expect([style.top, style.left, style.minWidth]).toEqual([
      "148px",
      "40px",
      "148px",
    ]);
    // Above it where the window ends.
    top = 600;
    fireEvent.scroll(window);
    expect(style.top).toBe("296px");
  } finally {
    spies.forEach((s) => s.mockRestore());
  }
});
