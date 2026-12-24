import { ApiError, getHosts, getMe } from "./client";

function stubFetch(status: number, body: string, statusText = "") {
  const fetched = vi.fn(async () => new Response(body, { status, statusText }));
  vi.stubGlobal("fetch", fetched);
  return fetched;
}

afterEach(() => {
  vi.unstubAllGlobals();
});

test("reads the hosts out of their envelope", async () => {
  const fetched = stubFetch(200, '{"hosts":[{"name":"web1"}]}');
  expect(await getHosts()).toEqual([{ name: "web1" }]);
  expect(fetched).toHaveBeenCalledWith("/api/v1/hosts", expect.anything());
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
