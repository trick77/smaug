import { render, screen, within } from "@testing-library/react";

import type { Container, Host } from "../api/client";
import { HostsPage } from "./Hosts";

function stubHosts(...hosts: Host[]) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => new Response(JSON.stringify({ hosts }))),
  );
}

afterEach(() => {
  vi.unstubAllGlobals();
});

function container(over: Partial<Container>): Container {
  return {
    runtime: "docker",
    name: "flow",
    image: "flow:1",
    id: `id-${over.name}`,
    excluded: false,
    error: "",
    lastLog: null,
    ...over,
  };
}

function host(over: Partial<Host>): Host {
  return {
    name: "web1",
    reportedName: "web1",
    state: "ok",
    lastSeen: new Date().toISOString(),
    agentVersion: "0.1.0",
    containers: [],
    error: "",
    ...over,
  };
}

test("each container says how its log is doing", async () => {
  const lastLog = new Date(Date.now() - 5.5 * 60_000).toISOString();
  stubHosts(
    host({
      containers: [
        container({ name: "flow", lastLog }),
        container({ name: "trakk" }),
        container({ name: "netra", excluded: true, lastLog }),
        container({ name: "db", lastLog, error: "log driver none" }),
      ],
    }),
  );
  render(<HostsPage />);
  const itemOf = (name: string) => screen.getByText(name).closest("li")!;

  await screen.findByText("flow");
  expect(screen.getByRole("cell", { name: /^4/ })).toBeInTheDocument();
  expect(itemOf("flow")).toHaveTextContent(/last log 5 min ago$/);
  expect(itemOf("trakk")).toHaveTextContent(/no logs yet$/);
  expect(within(itemOf("netra")).getByText("excluded")).toHaveClass(
    "text-faint",
  );
  expect(itemOf("netra")).not.toHaveTextContent("last log");
  expect(itemOf("db")).toHaveTextContent("last log 5 min ago");
  expect(within(itemOf("db")).getByText("log driver none")).toHaveClass(
    "warn-t",
  );
});

test("a host that never reported lists no containers", async () => {
  stubHosts(host({ state: "never", lastSeen: null, agentVersion: "" }));
  render(<HostsPage />);
  expect(await screen.findByText("never reported")).toBeInTheDocument();
  expect(screen.getAllByText("—")).toHaveLength(3);
  expect(screen.queryByRole("listitem")).toBeNull();
});
