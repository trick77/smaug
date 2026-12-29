import { renderHook, waitFor } from "@testing-library/react";

import { useLoad } from "../load";
import {
  ApiError,
  createApiToken,
  deleteApiToken,
  getApiTokens,
  getAppStats,
  getHosts,
  getLogFacets,
  getLogHistogram,
  getLogs,
  getMe,
  getNotificationChannels,
  getProblem,
  getProblemCount,
  getProblems,
  getSystemStats,
  getVolumeStats,
  groupProblem,
  sendTestNotification,
  setHostIntermittent,
  setProblemState,
  ungroupProblem,
  type Host,
  type LogPage,
  type LogQuery,
  type ProblemRef,
  type SystemStats,
  type VolumeStats,
} from "./client";
import notifications from "../test/fixtures/notifications.json";
import systemStats from "../test/fixtures/stats-system.json";
import volumeStats from "../test/fixtures/stats-volume.json";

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
    intermittent: false,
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

test("a host is marked not always on, and the mark taken away", async () => {
  const saved = vi.fn(async () => new Response(null, { status: 204 }));
  vi.stubGlobal("fetch", saved);
  await setHostIntermittent("a/b", true);
  expect(saved).toHaveBeenCalledExactlyOnceWith(
    "/api/v1/hosts/a%2Fb/intermittent",
    expect.objectContaining({ method: "PUT", body: '{"intermittent":true}' }),
  );
  await setHostIntermittent("nas", false);
  expect(saved).toHaveBeenLastCalledWith(
    "/api/v1/hosts/nas/intermittent",
    expect.objectContaining({ method: "PUT", body: '{"intermittent":false}' }),
  );
});

test("a log search sends its filters, a repeated field and the page", async () => {
  const page: LogPage = {
    lines: [],
    patterns: {},
    next: null,
    truncated: false,
  };
  const fetched = stubFetch(200, JSON.stringify(page));
  const query: LogQuery = {
    start: "2026-12-26T12:00:00.000Z",
    end: "2026-12-26T13:00:00.000Z",
    q: "i/o timeout",
    app: "",
    host: "web1",
    container: "",
    stream: "",
    level: "warn",
    fields: ["labels.a=1&2", "url=/x?y=z"],
    muted: false,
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
    ["limit", "200"],
    ["field", "labels.a=1&2"],
    ["field", "url=/x?y=z"],
  ];
  expect([...urls[0].searchParams]).toEqual(first);
  expect([...urls[1].searchParams]).toEqual([...first, ["before", next]]);
});

// The hub's own default is warn and above: "All levels" has to say so.
test("a search without a level asks for all of them", async () => {
  const fetched = stubFetch(200, '{"lines":[],"next":null,"truncated":false}');
  await getLogs({
    start: "a",
    end: "b",
    q: "",
    app: "flow",
    host: "",
    container: "",
    stream: "",
    level: "",
    fields: [],
    muted: false,
  });
  expect(fetched).toHaveBeenCalledWith(
    "/api/v1/logs?start=a&end=b&app=flow&level=all&limit=200",
    expect.anything(),
  );
});

test("the histogram takes a search's filters, without a page", async () => {
  const answer = { start: "a", end: "b", stepSeconds: 60, buckets: [] };
  const fetched = stubFetch(200, JSON.stringify(answer));
  const query: LogQuery = {
    start: "a",
    end: "b",
    q: "timeout",
    app: "",
    host: "",
    container: "",
    stream: "",
    level: "",
    fields: ["x=1", "y=2"],
    muted: true,
  };
  expect(await getLogHistogram(query)).toEqual(answer);
  expect(fetched).toHaveBeenLastCalledWith(
    "/api/v1/logs/histogram?start=a&end=b&q=timeout&level=all&field=x%3D1&field=y%3D2&muted=hide",
    expect.anything(),
  );
  fetched.mockResolvedValueOnce(new Response("{}"));
  const own = { ...query, q: "", fields: [], ownapp: "a b" };
  await getLogHistogram(own);
  expect(fetched).toHaveBeenLastCalledWith(
    "/api/v1/logs/histogram?start=a&end=b&level=all&ownapp=a+b&muted=hide",
    expect.anything(),
  );
  fetched.mockResolvedValueOnce(new Response("{}"));
  await getLogs(own);
  expect(fetched).toHaveBeenLastCalledWith(
    "/api/v1/logs?start=a&end=b&level=all&ownapp=a+b&limit=200&muted=hide",
    expect.anything(),
  );
});

test("the statistics are asked for since a duration ago", async () => {
  const fetched = stubFetch(200, '{"apps":[]}');
  expect(await getAppStats("24h")).toEqual({ apps: [] });
  expect(fetched).toHaveBeenLastCalledWith(
    "/api/v1/stats/apps?since=24h",
    expect.anything(),
  );
});

test("the problems, one a link asks for, their number and a decision", async () => {
  const fetched = stubFetch(200, '{"new":3}');
  expect(await getProblemCount()).toBe(3);
  expect(fetched).toHaveBeenLastCalledWith(
    "/api/v1/problems/count",
    expect.anything(),
  );
  for (const [id, path] of [
    ["", "/api/v1/problems"],
    ["a&b", "/api/v1/problems?id=a%26b"],
  ]) {
    fetched.mockResolvedValueOnce(new Response("{}"));
    await getProblems(id);
    expect(fetched).toHaveBeenLastCalledWith(path, expect.anything());
  }
  const ref: ProblemRef = {
    id: "g",
    state: "new",
    app: "netra",
    level: "error",
    template: "a <*>",
    cut: false,
    group: true,
    groupable: true,
  };
  fetched.mockResolvedValueOnce(new Response(JSON.stringify(ref)));
  expect(await getProblem("a/b")).toEqual(ref);
  expect(fetched).toHaveBeenLastCalledWith(
    "/api/v1/problems/a%2Fb",
    expect.anything(),
  );
  const saved = vi.fn(async () => new Response(null, { status: 204 }));
  vi.stubGlobal("fetch", saved);
  await setProblemState("a/b", "ignored");
  expect(saved).toHaveBeenCalledExactlyOnceWith(
    "/api/v1/problems/a%2Fb/state",
    expect.objectContaining({ method: "PUT", body: '{"state":"ignored"}' }),
  );
});

test("problems are grouped, tried first, and a group is ended", async () => {
  const group = { id: "g", template: "a <*>", members: 2, state: "new" };
  for (const dryRun of [true, false]) {
    const fetched = stubFetch(200, JSON.stringify(group));
    expect(await groupProblem("a/b", [1, 4], dryRun)).toEqual(group);
    expect(fetched).toHaveBeenCalledExactlyOnceWith(
      "/api/v1/problems/a%2Fb/group",
      {
        method: "POST",
        headers: {
          Accept: "application/json",
          "Content-Type": "application/json",
        },
        body: `{"words":[1,4],"dryRun":${dryRun}}`,
      },
    );
  }
  stubFetch(409, '{"error":"overlaps another group: a <*>"}');
  await expect(groupProblem("a", [1], true)).rejects.toMatchObject({
    status: 409,
    message: "overlaps another group: a <*>",
  });
  const ended = vi.fn(async () => new Response(null, { status: 204 }));
  vi.stubGlobal("fetch", ended);
  await ungroupProblem("a/b");
  expect(ended).toHaveBeenCalledExactlyOnceWith(
    "/api/v1/problems/a%2Fb/group",
    { headers: { Accept: "application/json" }, method: "DELETE" },
  );
});

// A GET is a request without a method.
const plainGet = { headers: { Accept: "application/json" } };

test("volume and system statistics are asked for a range", async () => {
  // The annotations check the fixtures, which the hub's tests read too.
  const volume: VolumeStats = volumeStats;
  const system: SystemStats = systemStats;
  let fetched = stubFetch(200, JSON.stringify(volume));
  expect(await getVolumeStats("24h")).toEqual(volume);
  expect(fetched).toHaveBeenCalledExactlyOnceWith(
    "/api/v1/stats/volume?range=24h",
    plainGet,
  );
  fetched = stubFetch(200, JSON.stringify(system));
  expect(await getSystemStats("30d")).toEqual(system);
  expect(fetched).toHaveBeenCalledExactlyOnceWith(
    "/api/v1/stats/system?range=30d",
    plainGet,
  );
});

test("the notification channels are read and tested", async () => {
  let fetched = stubFetch(200, JSON.stringify(notifications));
  expect(await getNotificationChannels()).toEqual(notifications.channels);
  expect(fetched).toHaveBeenCalledExactlyOnceWith(
    "/api/v1/settings/notifications",
    plainGet,
  );
  const result = { sent: ["pushover"], failed: [] };
  fetched = stubFetch(200, JSON.stringify(result));
  expect(await sendTestNotification()).toEqual(result);
  expect(fetched).toHaveBeenCalledExactlyOnceWith(
    "/api/v1/settings/notifications/test",
    { ...plainGet, method: "POST" },
  );
});

test("tokens are created and revoked", async () => {
  const created = { token: { id: 7 }, secret: "api_x" };
  const fetched = stubFetch(201, JSON.stringify(created));
  expect(await createApiToken("mac", 90)).toEqual(created);
  expect(fetched).toHaveBeenCalledWith("/api/v1/tokens", {
    method: "POST",
    headers: { Accept: "application/json", "Content-Type": "application/json" },
    body: '{"name":"mac","expiresInDays":90}',
  });
  const listed = stubFetch(200, '{"tokens":[]}');
  expect(await getApiTokens()).toEqual([]);
  expect(listed).toHaveBeenCalledWith("/api/v1/tokens", expect.anything());
  const gone = vi.fn(async () => new Response(null, { status: 204 }));
  vi.stubGlobal("fetch", gone);
  await deleteApiToken(7);
  expect(gone).toHaveBeenCalledWith(
    "/api/v1/tokens/7",
    expect.objectContaining({ method: "DELETE" }),
  );
});

test("the facets are asked for a range", async () => {
  const facets = { apps: ["flow"], hosts: ["web1"], containers: ["flow"] };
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
  const load = async () => "x";
  const opened = () => renderHook(() => useLoad(load, 0, "kind"));
  const page = opened();
  await waitFor(() => expect(page.result.current.data).toBe("x"));
  page.unmount();
  stubFetch(401, '{"error":"unauthorized"}');
  await expect(getMe()).rejects.toMatchObject({ status: 401 });
  expect(reload).toHaveBeenCalledTimes(1);
  // The answers the page kept are gone with the session.
  expect(opened().result.current.data).toBeUndefined();
  stubFetch(403, "{}");
  await expect(getMe()).rejects.toMatchObject({ status: 403 });
  expect(reload).toHaveBeenCalledTimes(1);
});
