import { fireEvent, render, screen } from "@testing-library/react";

import { ErrorBoundary } from "./ErrorBoundary";

function Broken(): never {
  throw new Error("no such field");
}

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

test("what throws leaves a message and a way out", () => {
  // React logs what it caught.
  const logged = vi.spyOn(console, "error").mockImplementation(() => {});
  const reload = vi.fn();
  vi.stubGlobal("location", { reload });
  render(
    <ErrorBoundary>
      <Broken />
    </ErrorBoundary>,
  );
  expect(screen.getByRole("alert")).toHaveTextContent("Smaug hit an error");
  expect(logged).toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "Reload" }));
  expect(reload).toHaveBeenCalledTimes(1);
});

test("what does not throw is shown as it is", () => {
  render(<ErrorBoundary>all well</ErrorBoundary>);
  expect(screen.getByText("all well")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
});
