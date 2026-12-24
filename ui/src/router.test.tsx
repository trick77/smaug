import { act, fireEvent, render, screen } from "@testing-library/react";

import { Link, parseRoute, sep, usePageTitle, useRoute } from "./router";

afterEach(() => {
  window.history.replaceState(null, "", "/");
});

test("parses every route", () => {
  expect(parseRoute("/")).toBe("logs");
  expect(parseRoute("/hosts/")).toBe("hosts");
  expect(parseRoute("/hosts/x")).toBe("notfound");
});

function Where() {
  const r = useRoute();
  usePageTitle(r);
  return <p>{r}</p>;
}

test("plain clicks and the back button move the route; the title follows", () => {
  render(
    <>
      <Where />
      <Link to="/hosts">go</Link>
    </>,
  );
  expect(document.title).toBe(`Smaug${sep}logs`);
  const a = screen.getByRole("link", { name: "go" });
  // A new tab stays the browser's.
  a.addEventListener("click", (e) => e.preventDefault(), { once: true });
  fireEvent.click(a, { metaKey: true });
  expect(window.location.pathname).toBe("/");
  fireEvent.click(a);
  expect(screen.getByText("hosts")).toBeInTheDocument();
  expect(document.title).toBe(`Smaug${sep}hosts`);
  act(() => {
    window.history.replaceState(null, "", "/");
    window.dispatchEvent(new PopStateEvent("popstate"));
  });
  expect(screen.getByText("logs")).toBeInTheDocument();
});
