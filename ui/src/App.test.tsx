import { fireEvent, render, screen, within } from "@testing-library/react";

import { App } from "./App";
import { getHosts, getMe, type Host } from "./api/client";

vi.mock("./api/client", () => ({ getHosts: vi.fn(), getMe: vi.fn() }));

const hosts = vi.mocked(getHosts);
const me = vi.mocked(getMe);

beforeEach(() => {
  hosts.mockReset();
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
    lastSeen: new Date().toISOString(),
    agentVersion: "0.1.0",
    containers: [],
    error: "",
    ...over,
  };
}

const rowOf = (name: string) => within(screen.getByText(name).closest("tr")!);

test("the logs page says there is nothing yet and leads to the hosts", async () => {
  hosts.mockResolvedValue([]);
  render(<App />);
  expect(screen.getByText("No log viewer yet")).toBeInTheDocument();
  expect(await screen.findByText("jan")).toBeInTheDocument();
  const form = screen.getByRole("button", { name: "Sign out" }).closest("form");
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
  expect(rowOf("web1").getByText("flow")).toBeInTheDocument();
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

test("without sign-in there is no sign-out", async () => {
  me.mockResolvedValue({ name: "", authDisabled: true });
  render(<App />);
  expect(await screen.findByText("Sign-in is off")).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Sign out" })).toBeNull();
});

test("an unknown path says so", () => {
  window.history.replaceState(null, "", "/nope");
  render(<App />);
  expect(screen.getByText("Page not found")).toBeInTheDocument();
});
