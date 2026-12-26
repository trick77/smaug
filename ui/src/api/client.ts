// The hub's JSON API.

const base = "/api/v1";

// Me is who the session belongs to. With authDisabled there is no sign-in and
// nobody to name.
export type Me = { name: string; authDisabled: boolean };

export type Container = {
  runtime: string;
  name: string;
  image: string;
  // "" from an agent too old to send it.
  id: string;
  excluded: boolean;
  // Why its log cannot be read, "" when it can.
  error: string;
  // When the hub last stored a line of it, null when never.
  lastLog: string | null;
};

export type Host = {
  name: string;
  reportedName: string;
  state: "ok" | "stale" | "never";
  lastSeen: string | null;
  agentVersion: string;
  containers: Container[];
  error: string;
};

export type Level = "debug" | "info" | "warn" | "error";

export type LogLine = {
  // RFC 3339 with up to nanoseconds.
  time: string;
  msg: string;
  // "" for a line without a known level, every raw one among them.
  level: Level | "";
  fields: Record<string, string>;
};

// LogPage is one page of a search, newest line first.
export type LogPage = {
  lines: LogLine[];
  // The next page's before, null on the last one. That page may be empty.
  next: string | null;
  // Lines are missing: too many share the page's oldest timestamp.
  truncated: boolean;
};

// LogFacets is who logged in a time range.
// apps are the names apps give themselves, raw lines have only a container.
export type LogFacets = {
  // null: finding them took too long.
  apps: string[] | null;
  hosts: string[];
  containers: string[];
};

// LogQuery is one search; "" leaves a filter out.
export type LogQuery = {
  start: string;
  end: string;
  q: string;
  // An app's own name, or a container's.
  app: string;
  host: string;
  container: string;
  stream: string;
  // This level and above.
  level: Level | "";
  // Exact field filters, each name=value.
  fields: string[];
};

// ApiError is a non-2xx answer; message is the hub's {"error": …} when it sent
// one.
export class ApiError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

async function send(path: string, init: RequestInit = {}): Promise<Response> {
  const res = await fetch(base + path, {
    ...init,
    headers: { Accept: "application/json", ...init.headers },
  });
  if (!res.ok) {
    // The session ended. A reload rather than a jump to /login: it passes the
    // hub's sign-in gate, which remembers this page to return to.
    if (res.status === 401) window.location.reload();
    throw new ApiError(res.status, await errorMessage(res));
  }
  return res;
}

async function get<T>(path: string): Promise<T> {
  return (await (await send(path)).json()) as T;
}

async function errorMessage(res: Response): Promise<string> {
  try {
    const body = (await res.json()) as { error?: unknown } | null;
    if (typeof body?.error === "string") return body.error;
  } catch {
    // not JSON: fall back to the status text
  }
  return res.statusText || `HTTP ${res.status}`;
}

export function getMe(): Promise<Me> {
  return get<Me>("/me");
}

export async function getHosts(): Promise<Host[]> {
  return (await get<{ hosts: Host[] }>("/hosts")).hosts;
}

const pageSize = 200;

// getLogs reads a search's newest lines, or with before (the previous page's
// next) the ones older than that.
export function getLogs(query: LogQuery, before?: string): Promise<LogPage> {
  const { fields, ...single } = query;
  const params = new URLSearchParams();
  for (const [name, value] of Object.entries(single)) {
    if (value) params.set(name, value);
  }
  // Without them the hub answers warn and above, and a shorter page.
  if (!query.level) params.set("level", "all");
  params.set("limit", String(pageSize));
  for (const f of fields) params.append("field", f);
  if (before) params.set("before", before);
  return get<LogPage>(`/logs?${params}`);
}

// ApiToken is a read-only API token; its secret is only in CreatedToken.
export type ApiToken = {
  id: number;
  name: string;
  // The secret's first characters.
  prefix: string;
  createdAt: string;
  // null never expires.
  expiresAt: string | null;
  lastUsedAt: string | null;
};

export type CreatedToken = { token: ApiToken; secret: string };

export async function getApiTokens(): Promise<ApiToken[]> {
  return (await get<{ tokens: ApiToken[] }>("/tokens")).tokens;
}

// createApiToken makes a token that expires after 30 or 90 days, or with 0
// never.
export async function createApiToken(
  name: string,
  expiresInDays: number,
): Promise<CreatedToken> {
  const res = await send("/tokens", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ name, expiresInDays }),
  });
  return (await res.json()) as CreatedToken;
}

export async function deleteApiToken(id: number): Promise<void> {
  await send(`/tokens/${id}`, { method: "DELETE" });
}

export function getLogFacets(start: string, end: string): Promise<LogFacets> {
  return get<LogFacets>(`/logs/facets?${new URLSearchParams({ start, end })}`);
}
