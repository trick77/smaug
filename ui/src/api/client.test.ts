import {
  ApiError,
  getHosts,
  getLogFacets,
  getLogs,
  getMe,
  type Host,
  type LogPage,
  type LogQuery,
} from "./client";

function stubFetch(status: number, body: string, statusText = "") {
  const fetched = vi.fn(async () => new Response(body, { status, statusText }));
  vi.stubGlobal("fetch", fetched);
  return fetched;
}

afterEach(() => {
  vi.unstubAllGlobals();
});

test("reads the hosts out of their envelope", async () => {
  const web1: Host = {
    name: "web1",
    reportedName: "web1.lan",
    state: "ok",
    lastSeen: "2026-12-04T12:00:00Z",
    agentVersion: "0.1.0",
    containers: [
      {
        runtime: "docker",
        name: "flow",
        image: "flow:1",
        id: "c1",
        excluded: false,
        error: "",
        lastLog: "2026-12-04T11:59:00Z",
      },
    ],
    error: "",
  };
  const fetched = stubFetch(200, JSON.stringify({ hosts: [web1] }));
  expect(await getHosts()).toEqual([web1]);
  expect(fetched).toHaveBeenCalledWith("/api/v1/hosts", expect.anything());
});

test("a log search sends its filters, a repeated field and the page", async () => {
  const page: LogPage = { lines: [], next: null, truncated: false };
  const fetched = stubFetch(200, JSON.stringify(page));
  const query: LogQuery = {
    start: "2026-12-26T12:00:00.000Z",
    end: "2026-12-26T13:00:00.000Z",
    q: "i/o timeout",
    host: "web1",
    container: "",
    stream: "",
    level: "warn",
    fields: ["labels.a=1&2", "url=/x?y=z"],
  };
  expect(await getLogs(query)).toEqual(page);
  const next = "2026-12-26T12:30:00.123456789Z";
  await getLogs(query, next);
  const urls = fetched.mock.calls.map(
    (args: unknown[]) => new URL(String(args[0]), "http://hub"),
  );
  expect(urls.map((u) => u.pathname)).toEqual(["/api/v1/logs", "/api/v1/logs"]);
  const first = [
    ["start", query.start],
    ["end", query.end],
    ["q", "i/o timeout"],
    ["host", "web1"],
    ["level", "warn"],
    ["field", "labels.a=1&2"],
    ["field", "url=/x?y=z"],
  ];
  expect([...urls[0].searchParams]).toEqual(first);
  expect([...urls[1].searchParams]).toEqual([...first, ["before", next]]);
});

test("the facets are asked for a range", async () => {
  const facets = { hosts: ["web1"], containers: ["flow"] };
  const fetched = stubFetch(200, JSON.stringify(facets));
  expect(await getLogFacets("2026-12-26T12:00:00Z", "b")).toEqual(facets);
  expect(fetched).toHaveBeenCalledWith(
    "/api/v1/logs/facets?start=2026-12-26T12%3A00%3A00Z&end=b",
    expect.anything(),
  );
});

test("a refused request says why", async () => {
  stubFetch(500, '{"error":"internal error"}');
  const err = await getMe().catch((e: unknown) => e);
  expect(err).toBeInstanceOf(ApiError);
  expect(err).toMatchObject({ status: 500, message: "internal error" });
  stubFetch(502, "<html>", "Bad Gateway");
  await expect(getMe()).rejects.toMatchObject({ message: "Bad Gateway" });
  stubFetch(504, "null");
  await expect(getMe()).rejects.toMatchObject({ message: "HTTP 504" });
});

// A reload, not a jump to /login: only the gate remembers the page to return to.
test("a 401 reloads the page and still throws", async () => {
  const reload = vi.fn();
  vi.stubGlobal("location", { ...window.location, reload });
  stubFetch(401, '{"error":"unauthorized"}');
  await expect(getMe()).rejects.toMatchObject({ status: 401 });
  expect(reload).toHaveBeenCalledTimes(1);
  stubFetch(403, "{}");
  await expect(getMe()).rejects.toMatchObject({ status: 403 });
  expect(reload).toHaveBeenCalledTimes(1);
});
