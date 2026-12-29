import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";

import { App } from "./App";
import {
  getApiTokens,
  getAppStats,
  getHosts,
  getLogFacets,
  getLogHistogram,
  getLogs,
  getMe,
  getProblemCount,
  getProblems,
  getSystemStats,
  setProblemState,
  type Host,
} from "./api/client";
import { problem, problemList } from "./test/problems";

vi.mock("./api/client", () => ({
  getApiTokens: vi.fn(),
  getAppStats: vi.fn(),
  getHosts: vi.fn(),
  getLogFacets: vi.fn(),
  getLogHistogram: vi.fn(),
  getLogs: vi.fn(),
  getMe: vi.fn(),
  getProblemCount: vi.fn(),
  getProblems: vi.fn(),
  getSystemStats: vi.fn(),
  getVolumeStats: vi.fn(() => Promise.reject(new Error("not here"))),
  setProblemState: vi.fn(),
}));

const hosts = vi.mocked(getHosts);
const me = vi.mocked(getMe);

const counted = {
  start: "2026-12-25T13:00:00Z",
  end: "2026-12-26T13:00:00Z",
  stepSeconds: 3600,
};

beforeEach(() => {
  hosts.mockReset();
  vi.mocked(getApiTokens).mockReset().mockResolvedValue([]);
  vi.mocked(getAppStats)
    .mockReset()
    .mockResolvedValue({ ...counted, previous: true, apps: [] });
  vi.mocked(getProblems).mockReset().mockResolvedValue(problemList());
  vi.mocked(getProblemCount).mockReset().mockResolvedValue(0);
  vi.mocked(setProblemState).mockReset().mockResolvedValue(undefined);
  vi.mocked(getSystemStats)
    .mockReset()
    .mockRejectedValue(new Error("not here"));
  vi.mocked(getLogHistogram)
    .mockReset()
    .mockResolvedValue({ ...counted, buckets: [] });
  vi.mocked(getLogs).mockReset().mockResolvedValue({
    lines: [],
    patterns: {},
    next: null,
    truncated: false,
  });
  vi.mocked(getLogFacets)
    .mockReset()
    .mockResolvedValue({ apps: [], hosts: [], containers: [] });
  me.mockReset().mockResolvedValue({ name: "jan", authDisabled: false });
});

afterEach(() => {
  window.history.replaceState(null, "", "/");
});

function host(over: Partial<Host>): Host {
  return {
    name: "web1",
    reportedName: over.name ?? "web1",
    state: "ok",
    intermittent: false,
    lastSeen: new Date().toISOString(),
    agentVersion: "0.1.0",
    containers: [],
    error: "",
    ...over,
  };
}

const rowOf = (name: string) => within(screen.getByText(name).closest("tr")!);

test("opens on the overview; the nav leads to the hosts", async () => {
  hosts.mockResolvedValue([]);
  render(<App />);
  expect(await screen.findByText("No new problems")).toBeInTheDocument();
  expect(await screen.findByText("jan")).toBeInTheDocument();
  const form = screen.getByRole("button", { name: "Log out" }).closest("form");
  expect(form).toHaveAttribute("method", "post");
  expect(form).toHaveAttribute("action", "/logout");

  fireEvent.click(
    within(screen.getByRole("navigation")).getByRole("link", { name: "Hosts" }),
  );
  expect(await screen.findByText("No hosts enrolled")).toBeInTheDocument();
  expect(screen.getByRole("link", { current: "page" })).toHaveTextContent(
    "Hosts",
  );
});

test("logging out leaves nothing of the overview behind", async () => {
  render(<App />);
  const nav = within(screen.getByRole("navigation"));
  await screen.findByText("No new problems");
  vi.mocked(getProblems).mockReturnValue(new Promise(() => {}));
  const comeBack = async () => {
    fireEvent.click(nav.getByRole("link", { name: "Logs" }));
    await screen.findByText("No lines match");
    fireEvent.click(nav.getByRole("link", { name: "Overview" }));
  };
  await comeBack();
  expect(screen.getByText("No new problems")).toBeInTheDocument();
  fireEvent.submit(
    screen.getByRole("button", { name: "Log out" }).closest("form")!,
  );
  await comeBack();
  expect(screen.queryByText("No new problems")).toBeNull();
});

test("the nav leads to the logs, the wordmark back to the overview", async () => {
  render(<App />);
  const nav = within(screen.getByRole("navigation"));
  expect(nav.getAllByRole("link").map((a) => a.textContent)).toEqual([
    "Overview",
    "Logs",
    "Hosts",
    "Statistics",
  ]);
  expect(nav.getByRole("link", { current: "page" })).toHaveTextContent(
    "Overview",
  );
  fireEvent.click(nav.getByRole("link", { name: "Logs" }));
  expect(window.location.pathname).toBe("/logs");
  expect(await screen.findByText("No lines match")).toBeInTheDocument();
  fireEvent.click(screen.getByRole("link", { name: "Smaug" }));
  expect(window.location.pathname).toBe("/");
  expect(
    await screen.findByText("No app logged in this range"),
  ).toBeInTheDocument();
});

test("the nav counts the new problems, anew after a decision", async () => {
  vi.mocked(getProblemCount).mockResolvedValue(2);
  vi.mocked(getProblems).mockResolvedValue(
    problemList({ new: [problem("a")] }),
  );
  render(<App />);
  const nav = within(screen.getByRole("navigation"));
  expect(
    await nav.findByRole("link", { name: "Overview 2 new problems" }),
  ).toBeInTheDocument();
  // One that cannot be read stays as it was.
  vi.mocked(getProblemCount).mockRejectedValueOnce(new Error("down"));
  fireEvent.click(nav.getByRole("link", { name: "Logs" }));
  expect(await screen.findByText("No lines match")).toBeInTheDocument();
  expect(nav.getByText("2")).toBeInTheDocument();

  fireEvent.click(nav.getByRole("link", { name: /^Overview/ }));
  await waitFor(() =>
    expect(screen.getByRole("button", { name: "Refresh" })).not.toHaveClass(
      "busy",
    ),
  );
  vi.mocked(getProblemCount).mockResolvedValue(7);
  fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
  expect(await nav.findByText("7")).toBeInTheDocument();
  vi.mocked(getProblemCount).mockResolvedValue(0);
  fireEvent.click(await screen.findByRole("button", { name: "Done" }));
  // None is no number.
  expect(
    await nav.findByRole("link", { name: "Overview" }),
  ).toBeInTheDocument();
});

test("an old link to the logs shows them, in its place", async () => {
  window.history.replaceState(null, "", "/?field=pattern%3Dabc&range=7d");
  const entries = window.history.length;
  render(<App />);
  expect(await screen.findByText("No lines match")).toBeInTheDocument();
  expect(window.location.pathname + window.location.search).toBe(
    "/logs?field=pattern%3Dabc&range=7d",
  );
  expect(window.history.length).toBe(entries);
  expect(getProblems).not.toHaveBeenCalled();
});

test("the nav leads to the statistics, the user area to the settings", async () => {
  render(<App />);
  expect(await screen.findByText("jan")).toBeInTheDocument();
  const nav = within(screen.getByRole("navigation", { name: "Main" }));
  fireEvent.click(nav.getByRole("link", { name: "Statistics" }));
  expect(window.location.pathname).toBe("/statistics");
  expect(
    screen.getByRole("heading", { name: "Statistics" }),
  ).toBeInTheDocument();
  expect(nav.getByRole("link", { current: "page" })).toHaveTextContent(
    "Statistics",
  );

  const settings = screen.getByRole("link", { name: "Settings" });
  expect(settings).not.toHaveAttribute("aria-current");
  fireEvent.click(settings);
  expect(window.location.pathname).toBe("/settings");
  expect(await screen.findByText("No API tokens")).toBeInTheDocument();
  expect(settings).toHaveAttribute("aria-current", "page");
  expect(nav.queryByRole("link", { current: "page" })).toBeNull();
  expect(nav.queryByRole("link", { name: "API tokens" })).toBeNull();
});

test("lists hosts with state, agent and containers", async () => {
  window.history.replaceState(null, "", "/hosts");
  hosts.mockResolvedValue([
    host({
      reportedName: "web1.lan",
      containers: [
        {
          runtime: "docker",
          name: "flow",
          image: "flow:1",
          id: "c1",
          excluded: false,
          error: "",
          lastLog: null,
        },
      ],
    }),
    host({ name: "db1", state: "stale", error: "socket /x.sock: down" }),
    host({ name: "new1", state: "never", lastSeen: null, agentVersion: "" }),
  ]);
  render(<App />);
  expect(await screen.findByText("web1.lan")).toBeInTheDocument();
  expect(rowOf("web1").getByText("reporting")).toBeInTheDocument();
  expect(rowOf("web1").getByText("just now")).toBeInTheDocument();
  expect(screen.getAllByRole("link", { name: "flow" })).toHaveLength(2);
  expect(rowOf("db1").getByText("silent")).toHaveClass("warn-t");
  expect(rowOf("db1").getByText("socket /x.sock: down")).toBeInTheDocument();
  expect(rowOf("new1").getByText("never reported")).toBeInTheDocument();
  expect(rowOf("new1").getAllByText("—")).toHaveLength(3);
});

test("a failed load offers a retry", async () => {
  window.history.replaceState(null, "", "/hosts");
  hosts
    .mockRejectedValueOnce(new Error("internal error"))
    .mockResolvedValue([host({})]);
  render(<App />);
  expect(await screen.findByRole("alert")).toHaveTextContent("internal error");
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  expect(await screen.findByText("web1")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("without log-in there is no log-out", async () => {
  me.mockResolvedValue({ name: "", authDisabled: true });
  render(<App />);
  expect(await screen.findByText("Log-in is off")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Log out" })).toBeNull();
  expect(screen.getByRole("link", { name: "Settings" })).toBeInTheDocument();
});

test("an unknown path says so", () => {
  window.history.replaceState(null, "", "/nope");
  render(<App />);
  expect(screen.getByText("Page not found")).toBeInTheDocument();
});
