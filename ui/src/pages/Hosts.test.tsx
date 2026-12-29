import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";

import type { Container, Host } from "../api/client";
import { refreshMs } from "../data";
import { HostsPage } from "./Hosts";

function stubHosts(...hosts: Host[]) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => new Response(JSON.stringify({ hosts }))),
  );
}

beforeEach(() => {
  window.history.replaceState(null, "", "/hosts");
});
afterEach(() => {
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

const min = 60_000;
const hour = 60 * min;
const day = 24 * hour;
// Half a minute off the step, so a slow run stays inside it.
const ago = (ms: number) => new Date(Date.now() - ms - min / 2).toISOString();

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
    name: "ark",
    reportedName: over.name ?? "ark",
    state: "ok",
    intermittent: false,
    lastSeen: new Date().toISOString(),
    agentVersion: "0.1.0",
    containers: [],
    error: "",
    ...over,
  };
}

const noDriver = "logging driver none";
const containers = [
  container({ name: "loom-web-1", lastLog: ago(5 * min) }),
  container({ name: "loom-db-1", lastLog: ago(3 * day) }),
  container({ name: "loom-off-1", excluded: true, lastLog: ago(0) }),
  container({ name: "loom-bad-1", error: noDriver }),
  container({ name: "traefik", lastLog: ago(5 * hour) }),
  container({ name: "ntfy" }),
];
const ark = host({ containers });
const vault = host({
  name: "vault",
  containers: [container({ name: "syncthing", lastLog: ago(0) })],
});

const toggle = (name: string) => screen.findByRole("button", { name });
const rowOf = async (name: string) => (await toggle(name)).closest("tr")!;
const links = () => screen.queryAllByRole("link").map((a) => a.textContent);
// The section under a heading, from the open host's detail.
const section = (name: RegExp) =>
  screen.getByRole("heading", { name }).closest("section")!;
const linksIn = (el: HTMLElement) =>
  within(el)
    .getAllByRole("link")
    .map((a) => a.textContent);
const pick = (name: RegExp) =>
  fireEvent.click(screen.getByRole("radio", { name }));
const filter = (value: string) =>
  fireEvent.change(screen.getByRole("searchbox"), { target: { value } });

test("a host's row counts its containers, one tick each", async () => {
  stubHosts(ark, vault);
  render(<HostsPage />);
  const row = await rowOf("ark");
  const cell = within(row).getAllByRole("cell")[4];
  expect(within(cell).getByText("6")).toBeInTheDocument();
  expect(within(cell).getByText("1 unreadable")).toHaveClass("warn-t");
  expect(within(cell).getByText("1 no logs yet")).toBeInTheDocument();
  // What the row leaves to the strip's colours.
  expect(
    within(cell).getByText("2 logging, 1 quiet over 24 h, 1 excluded"),
  ).toHaveClass("sr-only");

  const strip = cell.querySelector(".strip")!;
  expect(strip).toHaveAttribute("aria-hidden", "true");
  expect([...strip.children].map((t) => t.getAttribute("title"))).toEqual([
    "loom-web-1, last log 5 min ago",
    "traefik, last log 5 h ago",
    "loom-db-1, last log 3 days ago",
    "ntfy, no logs yet",
    `loom-bad-1, ${noDriver}`,
    "loom-off-1, excluded",
  ]);

  const other = await rowOf("vault");
  expect(other.querySelectorAll(".tick")).toHaveLength(1);
  expect(other).not.toHaveTextContent(/unreadable|no logs yet/);
});

test("a host opens and closes, and the URL keeps it over a reload", async () => {
  stubHosts(ark, vault);
  const { unmount } = render(<HostsPage />);
  // Several hosts: all closed.
  expect(await toggle("ark")).toHaveAttribute("aria-expanded", "false");
  expect(links()).toEqual([]);

  fireEvent.click(await toggle("vault"));
  expect(await toggle("vault")).toHaveAttribute("aria-expanded", "true");
  expect(links()).toEqual(["syncthing"]);
  // The row around the button does the same.
  fireEvent.click(await rowOf("ark"));
  expect(window.location.search).toBe("?open=vault&open=ark");

  unmount();
  render(<HostsPage />);
  expect(await toggle("vault")).toHaveAttribute("aria-expanded", "true");
  expect(await toggle("ark")).toHaveAttribute("aria-expanded", "true");
  fireEvent.click(await toggle("vault"));
  expect(window.location.search).toBe("?open=ark");
  expect(links()).not.toContain("syncthing");
});

test("a single host is open until it is closed", async () => {
  stubHosts(vault);
  const { unmount } = render(<HostsPage />);
  expect(await toggle("vault")).toHaveAttribute("aria-expanded", "true");
  fireEvent.click(await toggle("vault"));
  expect(await toggle("vault")).toHaveAttribute("aria-expanded", "false");
  expect(window.location.search).toBe("?open=");

  unmount();
  render(<HostsPage />);
  expect(await toggle("vault")).toHaveAttribute("aria-expanded", "false");
  expect(links()).toEqual([]);
});

test("a refresh with a second host keeps the first one open", async () => {
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  try {
    stubHosts(vault, host({}));
    const { unmount } = render(<HostsPage />);
    expect(await toggle("vault")).toHaveAttribute("aria-expanded", "true");

    stubHosts(vault, ark);
    act(() => {
      vi.advanceTimersByTime(refreshMs);
    });
    expect(await toggle("ark")).toHaveAttribute("aria-expanded", "false");
    expect(await toggle("vault")).toHaveAttribute("aria-expanded", "true");
    expect(window.location.search).toBe("");

    fireEvent.click(await toggle("ark"));
    expect(window.location.search).toBe("?open=vault&open=ark");
    unmount();
  } finally {
    vi.useRealTimers();
  }
});

test("selecting text in a row does not toggle the host", async () => {
  stubHosts(ark, vault);
  render(<HostsPage />);
  const row = await rowOf("ark");
  const text = within(row).getByText("reporting");
  const selection = window.getSelection()!;
  try {
    selection.selectAllChildren(text);
    fireEvent.click(text);
    expect(await toggle("ark")).toHaveAttribute("aria-expanded", "false");
    // The button does, whatever is selected.
    fireEvent.click(await toggle("ark"));
    expect(await toggle("ark")).toHaveAttribute("aria-expanded", "true");
  } finally {
    selection.removeAllRanges();
  }
  fireEvent.click(text);
  expect(await toggle("ark")).toHaveAttribute("aria-expanded", "false");
});

test("a version cut by its column is whole in the title", async () => {
  const agentVersion = "dev-abc1234-dirty";
  stubHosts(host({ agentVersion }));
  render(<HostsPage />);
  expect(await screen.findByText(agentVersion)).toHaveAttribute(
    "title",
    agentVersion,
  );
});

test("what needs a look comes first and stays in its group", async () => {
  stubHosts(ark);
  render(<HostsPage />);
  await toggle("ark");
  expect(
    screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent),
  ).toEqual([
    "Needs a look",
    "loom 4 containers, newest 5 min",
    "Other 2 containers, newest 5 h",
  ]);
  const needs = section(/^Needs a look/);
  expect(linksIn(needs)).toEqual(["loom-bad-1", "ntfy"]);
  expect(within(needs).getByText(noDriver)).toHaveClass("warn-t");
  expect(within(needs).getByText("no logs yet")).toBeInTheDocument();

  const items = within(section(/^loom/)).getAllByRole("listitem");
  expect(items.map((li) => li.textContent)).toEqual([
    "loom-bad-1unreadable",
    "loom-db-13 days",
    "loom-off-1excluded",
    "loom-web-15 min",
  ]);
  expect(linksIn(section(/^Other/))).toEqual(["ntfy", "traefik"]);
});

test("filter, switch and sort act on the host's list and outlive closing it", async () => {
  stubHosts(ark, vault);
  render(<HostsPage />);
  fireEvent.click(await toggle("ark"));

  pick(/^Last log/);
  expect(linksIn(section(/^loom/))[0]).toBe("loom-web-1");
  filter("WEB");
  expect(links()).toEqual(["loom-web-1"]);
  expect(section(/^loom/)).toHaveTextContent("1 of 4 containers");
  // The switch counts the host's containers, not the filter's.
  expect(screen.getByRole("radio", { name: "All 6" })).toBeChecked();

  fireEvent.click(await toggle("ark"));
  expect(screen.queryByRole("searchbox")).toBeNull();
  fireEvent.click(await toggle("ark"));
  expect(screen.getByRole("searchbox")).toHaveValue("WEB");
  expect(screen.getByRole("radio", { name: "Last log" })).toBeChecked();

  pick(/^Needs a look 2/);
  expect(screen.getByText("No container matches “WEB”.")).toBeInTheDocument();
  filter("");
  expect(linksIn(section(/^Needs a look/))).toEqual(["loom-bad-1", "ntfy"]);
  expect(linksIn(section(/^loom/))).toEqual(["loom-bad-1"]);

  pick(/^Quiet over 24 h 1/);
  expect(links()).toEqual(["loom-db-1"]);
});

test("each host has a view of its own, and an empty switch says so", async () => {
  stubHosts(ark, vault);
  window.history.replaceState(null, "", "/hosts?open=ark&open=vault");
  render(<HostsPage />);
  await toggle("vault");
  const detail = screen
    .getByRole("searchbox", { name: "Filter the containers of vault" })
    .closest("tr")!;
  const inVault = within(detail);
  fireEvent.click(inVault.getByRole("radio", { name: "Needs a look 0" }));
  expect(inVault.getByText("No container needs a look.")).toBeInTheDocument();
  fireEvent.click(inVault.getByRole("radio", { name: "Quiet over 24 h 0" }));
  expect(
    inVault.getByText("No container has been quiet for over 24 h."),
  ).toBeInTheDocument();
  expect(screen.getByRole("radio", { name: "All 6" })).toBeChecked();
});

test("a container leads to its lines", async () => {
  stubHosts(ark);
  render(<HostsPage />);
  await toggle("ark");
  const hrefIn = (group: RegExp, name: string) =>
    within(section(group)).getByRole("link", { name }).getAttribute("href");
  expect(hrefIn(/^loom/, "loom-web-1")).toBe(
    "/logs?host=ark&container=loom-web-1&range=7d",
  );
  expect(hrefIn(/^loom/, "loom-db-1")).toBe(
    "/logs?host=ark&container=loom-db-1&range=7d",
  );
  expect(hrefIn(/^Needs a look/, "ntfy")).toBe(
    "/logs?host=ark&container=ntfy&range=1h",
  );
});

test("a host that never reported has nothing to open", async () => {
  stubHosts(host({ state: "never", lastSeen: null, agentVersion: "" }));
  render(<HostsPage />);
  expect(await screen.findByText("never reported")).toBeInTheDocument();
  expect(screen.getAllByText("—")).toHaveLength(3);
  expect(screen.queryByRole("button")).toBeNull();
  expect(screen.queryByText(/One tick per container/)).toBeNull();
});

const box = (name: string) =>
  screen.findByRole("checkbox", { name: `Not always on: ${name}` });

test("a host not always on is off, not silent", async () => {
  stubHosts(
    host({ name: "nas", state: "stale", intermittent: true }),
    host({ name: "db", state: "stale" }),
    host({ name: "new", state: "never", intermittent: true, lastSeen: null }),
    host({ name: "lab", intermittent: true }),
  );
  render(<HostsPage />);
  const cells = async (name: string) =>
    within((await screen.findByText(name)).closest("tr")!);

  const nas = await cells("nas");
  expect(nas.getByRole("img", { name: "off" })).toBeInTheDocument();
  expect(nas.queryByText(/silent|off/)).toBeNull();
  expect(nas.getByText("nas")).toHaveClass("text-muted");
  expect(nas.getByText("just now")).toBeInTheDocument();

  const db = await cells("db");
  expect(db.getByText("silent")).toHaveClass("warn-t");
  expect(db.getByText("db")).not.toHaveClass("text-muted");
  expect((await cells("new")).getByText("never reported")).toBeInTheDocument();
  expect((await cells("lab")).getByText("reporting")).toBeInTheDocument();
  expect(screen.getAllByRole("img")).toHaveLength(1);

  expect(await box("nas")).toBeChecked();
  expect(await box("db")).not.toBeChecked();
});

// A hub with one host that has containers and one that has not. It answers a
// PUT only when the test says so.
function stubHub() {
  let intermittent = false;
  const answers: ((res: Response) => void)[] = [];
  const fetched = vi.fn((_url: string, init?: RequestInit) => {
    if (init?.method === "PUT") {
      return new Promise<Response>((resolve) => answers.push(resolve));
    }
    const hosts = [host({ containers, state: "stale", intermittent }), vault];
    return Promise.resolve(new Response(JSON.stringify({ hosts })));
  });
  vi.stubGlobal("fetch", fetched);
  return {
    puts: () => fetched.mock.calls.filter(([, i]) => i?.method === "PUT"),
    save: () => {
      intermittent = true;
      answers.shift()!(new Response(null, { status: 204 }));
    },
    refuse: () =>
      answers.shift()!(new Response('{"error":"disk full"}', { status: 500 })),
  };
}

test("the checkbox saves, reloads the list and leaves the row closed", async () => {
  const hub = stubHub();
  render(<HostsPage />);
  fireEvent.click(await box("ark"));
  expect(await box("ark")).toBeDisabled();
  expect(await box("vault")).toBeEnabled();
  expect(hub.puts()).toEqual([
    [
      "/api/v1/hosts/ark/intermittent",
      expect.objectContaining({ body: '{"intermittent":true}' }),
    ],
  ]);

  hub.save();
  expect(await screen.findByRole("img", { name: "off" })).toBeInTheDocument();
  expect(await box("ark")).toBeChecked();
  expect(await box("ark")).toBeEnabled();

  // Beside the box, still on its label.
  fireEvent.click((await box("ark")).closest("label")!);
  expect(await toggle("ark")).toHaveAttribute("aria-expanded", "false");
  expect(window.location.search).toBe("");
});

test("a refused save says so, keeps the hub's value and can be repeated", async () => {
  const hub = stubHub();
  render(<HostsPage />);
  fireEvent.click(await box("ark"));
  hub.refuse();
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "Not saved for ark: disk full",
  );
  expect(await box("ark")).not.toBeChecked();
  expect(await box("ark")).toBeEnabled();

  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  expect(screen.queryByRole("alert")).toBeNull();
  expect(hub.puts()).toHaveLength(2);
  hub.save();
  expect(await screen.findByRole("img", { name: "off" })).toBeInTheDocument();
  expect(await box("ark")).toBeChecked();
});

// A hub whose every answer the test gives, to the oldest request of the kind.
function stubHeldHub() {
  const waiting = {
    GET: [] as ((res: Response) => void)[],
    PUT: [] as ((res: Response) => void)[],
  };
  const fetched = vi.fn(
    (_url: string, init?: RequestInit) =>
      new Promise<Response>((resolve) =>
        waiting[init?.method === "PUT" ? "PUT" : "GET"].push(resolve),
      ),
  );
  vi.stubGlobal("fetch", fetched);
  const answer = async (method: "GET" | "PUT", res: Response) => {
    await waitFor(() => expect(waiting[method]).not.toHaveLength(0));
    await act(async () => waiting[method].shift()!(res));
  };
  const refusal = () => new Response('{"error":"disk full"}', { status: 500 });
  return {
    list: (...hosts: Host[]) =>
      answer("GET", new Response(JSON.stringify({ hosts }))),
    failList: () => answer("GET", refusal()),
    save: () => answer("PUT", new Response(null, { status: 204 })),
    refuse: () => answer("PUT", refusal()),
    puts: () =>
      fetched.mock.calls
        .filter(([, init]) => init?.method === "PUT")
        .map(([url, init]) => [url, init!.body]),
  };
}

test("a saved box keeps its new value and waits until the list has it", async () => {
  const hub = stubHeldHub();
  render(<HostsPage />);
  await hub.list(ark, vault);
  fireEvent.click(await box("ark"));
  expect(await box("ark")).toBeChecked();
  expect(await box("ark")).toBeDisabled();

  await hub.save();
  expect(await box("ark")).toBeChecked();
  expect(await box("ark")).toBeDisabled();

  await hub.failList();
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "Could not load: disk full",
  );
  expect(await box("ark")).toBeChecked();
  expect(await box("ark")).toBeDisabled();

  // From here the hub's word counts, whatever was saved.
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  await hub.list(ark, vault);
  await waitFor(async () => expect(await box("ark")).toBeEnabled());
  expect(await box("ark")).not.toBeChecked();
});

test("a list that arrives during the save does not end the wait", async () => {
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  try {
    const hub = stubHeldHub();
    const { unmount } = render(<HostsPage />);
    await hub.list(ark, vault);
    fireEvent.click(await box("ark"));
    act(() => {
      vi.advanceTimersByTime(refreshMs);
    });
    await hub.list(host({ containers, error: "refreshed" }), vault);
    expect(await screen.findByText("refreshed")).toBeInTheDocument();
    expect(await box("ark")).toBeChecked();

    await hub.save();
    expect(await box("ark")).toBeChecked();
    expect(await box("ark")).toBeDisabled();
    unmount();
  } finally {
    vi.useRealTimers();
  }
});

test("each host has a failure of its own, gone once that host is saved", async () => {
  const hub = stubHeldHub();
  const lab = host({ name: "lab" });
  render(<HostsPage />);
  await hub.list(ark, vault, lab);
  const notes = () => screen.queryAllByRole("alert").map((n) => n.textContent);
  const arkNote = "Not saved for ark: disk fullRetry";
  const vaultNote = "Not saved for vault: disk fullRetry";

  fireEvent.click(await box("ark"));
  await hub.refuse();
  await waitFor(() => expect(notes()).toEqual([arkNote]));
  fireEvent.click(await box("vault"));
  await hub.refuse();
  await waitFor(() => expect(notes()).toEqual([arkNote, vaultNote]));

  fireEvent.click(await box("lab"));
  await hub.save();
  expect(await box("lab")).toBeChecked();
  expect(notes()).toEqual([arkNote, vaultNote]);

  fireEvent.click(screen.getAllByRole("button", { name: "Retry" })[0]);
  expect(notes()).toEqual([vaultNote]);
  await hub.save();
  expect(await box("ark")).toBeChecked();
  expect(notes()).toEqual([vaultNote]);
  const on = '{"intermittent":true}';
  expect(hub.puts()).toEqual([
    ["/api/v1/hosts/ark/intermittent", on],
    ["/api/v1/hosts/vault/intermittent", on],
    ["/api/v1/hosts/lab/intermittent", on],
    ["/api/v1/hosts/ark/intermittent", on],
  ]);
});

test("a host's error and its other name stand under state and name", async () => {
  stubHosts(host({ error: "docker: permission denied", reportedName: "ark2" }));
  render(<HostsPage />);
  expect(await screen.findByText("docker: permission denied")).toHaveClass(
    "l2",
    "warn-t",
  );
  expect(screen.getByText("ark2")).toHaveClass("l2");
});
