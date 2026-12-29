import { render, screen } from "@testing-library/react";

import { Flash } from "./Flash";

test("a figure lights up when it changes, not at first nor in another range", () => {
  const { rerender } = render(<Flash of="24h">5</Flash>);
  expect(screen.getByText("5")).not.toHaveClass("flash");
  rerender(<Flash of="24h">5</Flash>);
  expect(screen.getByText("5")).not.toHaveClass("flash");

  rerender(<Flash of="24h">6</Flash>);
  const six = screen.getByText("6");
  expect(six).toHaveClass("flash");
  // Each change is an element of its own: its animation runs again.
  rerender(<Flash of="24h">7</Flash>);
  expect(screen.getByText("7")).toHaveClass("flash");
  expect(screen.getByText("7")).not.toBe(six);

  rerender(<Flash of="7d">70</Flash>);
  expect(screen.getByText("70")).not.toHaveClass("flash");
});
