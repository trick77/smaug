import { act, fireEvent, render, screen } from "@testing-library/react";

import {
  Link,
  logsUrl,
  movedTo,
  navigate,
  parseRoute,
  sep,
  setQuery,
  usePageTitle,
  usePath,
  useQuery,
  useRoute,
} from "./router";

afterEach(() => {
  window.history.replaceState(null, "", "/");
});

test("parses every route", () => {
  expect(parseRoute("/")).toBe("overview");
  expect(parseRoute("/logs")).toBe("logs");
  expect(parseRoute("/hosts/")).toBe("hosts");
  expect(parseRoute("/statistics")).toBe("statistics");
  expect(parseRoute("/settings")).toBe("settings");
  expect(parseRoute("/settings/tokens")).toBe("settings");
  expect(parseRoute("/settings/notifications/")).toBe("settings");
  expect(parseRoute("/tokens")).toBe("settings");
  expect(parseRoute("/settings/x")).toBe("notfound");
  expect(parseRoute("/hosts/x")).toBe("notfound");
});

test.each([
  ["/", undefined],
  ["/?range=7d&app=netra&problem=x&open=netra", undefined],
  ["/logs?q=x", undefined],
  ["/hosts", undefined],
  ["/?q=a+b&field=x%3D1&field=y%3D2", "/logs?q=a+b&field=x%3D1&field=y%3D2"],
  ["/?level=error&range=7d", "/logs?level=error&range=7d"],
  ["/?host=web1", "/logs?host=web1"],
  ["/?ownapp=flow&start=a&end=b", "/logs?ownapp=flow&start=a&end=b"],
  ["/overview", "/"],
  ["/overview?range=7d&open=x", "/?range=7d&open=x"],
  ["/patterns", "/"],
  ["/patterns/?show=muted&app=a+b", "/?app=a+b"],
])("the old address %s leads to %s", (from, to) => {
  const url = new URL(from, "http://hub");
  expect(movedTo(url.pathname, url.searchParams)).toBe(to);
});

function Path() {
  return <p data-testid="path">{usePath()}</p>;
}

test("the path follows navigate, which can replace the entry", () => {
  window.history.replaceState(null, "", "/settings/");
  render(<Path />);
  const shown = screen.getByTestId("path");
  expect(shown).toHaveTextContent(/^\/settings$/);
  const entries = window.history.length;
  act(() => navigate("/settings/notifications"));
  expect(shown).toHaveTextContent("/settings/notifications");
  expect(window.history.length).toBe(entries + 1);
  act(() => navigate("/settings/tokens", { replace: true }));
  expect(shown).toHaveTextContent("/settings/tokens");
  expect(window.history.length).toBe(entries + 1);
});

test("an empty value stays in the URL only where asked for", () => {
  window.history.replaceState(null, "", "/hosts");
  setQuery(new URLSearchParams("q=&open="), { keepEmpty: ["open"] });
  expect(window.location.search).toBe("?open=");
});

test("logsUrl encodes its filters", () => {
  expect(logsUrl({ host: "web 1", range: "1h" })).toBe(
    "/logs?host=web+1&range=1h",
  );
});

function Where() {
  const r = useRoute();
  usePageTitle(r);
  return <p>{r}</p>;
}

function Query() {
  const q = useQuery();
  return (
    <p data-testid="query">{[...q].map(([k, v]) => `${k}:${v}`).join(" ")}</p>
  );
}

test("the query is read from the URL and set without leaving the page", () => {
  window.history.replaceState(null, "", "/hosts?q=a+b&field=x=1&field=y=2");
  render(
    <>
      <Where />
      <Query />
      <Link to="/">home</Link>
    </>,
  );
  const shown = screen.getByTestId("query");
  expect(shown).toHaveTextContent("q:a b field:x=1 field:y=2");

  const entries = window.history.length;
  const params = new URLSearchParams({ q: "", host: "web1" });
  params.append("field", "url=/?a=b");
  act(() => setQuery(params));
  expect(shown).toHaveTextContent("host:web1 field:url=/?a=b");
  expect(window.location.search).toBe("?host=web1&field=url%3D%2F%3Fa%3Db");
  expect(window.history.length).toBe(entries + 1);
  expect(screen.getByText("hosts")).toBeInTheDocument();

  act(() => setQuery(new URLSearchParams("q=c"), { replace: true }));
  expect(shown).toHaveTextContent("q:c");
  expect(window.history.length).toBe(entries + 1);
  act(() => setQuery(new URLSearchParams()));
  expect(window.location.pathname + window.location.search).toBe("/hosts");

  act(() => setQuery(new URLSearchParams("q=d")));
  fireEvent.click(screen.getByRole("link", { name: "home" }));
  expect(shown).toBeEmptyDOMElement();
  expect(screen.getByText("overview")).toBeInTheDocument();
});

test("plain clicks and the back button move the route; the title follows", () => {
  render(
    <>
      <Where />
      <Link to="/hosts">go</Link>
    </>,
  );
  expect(document.title).toBe(`Smaug${sep}overview`);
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
  expect(screen.getByText("overview")).toBeInTheDocument();
});

test("a link whose onClick prevents the default stays on the page", () => {
  render(
    <>
      <Where />
      <Link to="/hosts" onClick={(e) => e.preventDefault()}>
        go
      </Link>
    </>,
  );
  fireEvent.click(screen.getByRole("link", { name: "go" }));
  expect(window.location.pathname).toBe("/");
  expect(screen.getByText("overview")).toBeInTheDocument();
});
