// Using a Combobox in tests, or a select the same way.
import { fireEvent, screen, within } from "@testing-library/react";

const field = (name: string) => screen.getByRole("combobox", { name });

// pick chooses the option of this name, "" for the first: no choice.
export function pick(name: string, option: string) {
  const control = field(name);
  if (control instanceof HTMLSelectElement) {
    fireEvent.change(control, { target: { value: option } });
    return;
  }
  fireEvent.click(control);
  const list = within(screen.getByRole("listbox", { name }));
  fireEvent.click(
    option
      ? list.getByRole("option", { name: option })
      : list.getAllByRole("option")[0],
  );
}

// optionsOf opens the list, reads it and closes it.
export function optionsOf(name: string) {
  fireEvent.click(field(name));
  const all = within(screen.getByRole("listbox", { name }))
    .getAllByRole("option")
    .map((o) => o.textContent);
  fireEvent.keyDown(field(name), { key: "Escape" });
  return all;
}
