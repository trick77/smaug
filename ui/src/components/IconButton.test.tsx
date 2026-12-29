import { fireEvent, render, screen } from "@testing-library/react";

import { IconButton } from "./IconButton";

test("an icon says its name to the eye and to a screen reader", () => {
  const onClick = vi.fn();
  render(<IconButton icon="trash" label="Revoke ci" onClick={onClick} />);
  const button = screen.getByRole("button", { name: "Revoke ci" });
  expect(button).toHaveAttribute("title", "Revoke ci");
  // Never one that sends a form by accident.
  expect(button).toHaveAttribute("type", "button");
  expect(button).not.toHaveClass("btn");
  fireEvent.click(button);
  expect(onClick).toHaveBeenCalledTimes(1);
});

test("the icon spins only while its request runs", () => {
  const { rerender } = render(<IconButton icon="refresh" label="Refresh" />);
  const button = screen.getByRole("button", { name: "Refresh" });
  expect(button).not.toHaveClass("busy");
  rerender(<IconButton icon="refresh" label="Refresh" busy />);
  expect(button).toHaveClass("busy");
  expect(button).toHaveAttribute("aria-busy", "true");
});
