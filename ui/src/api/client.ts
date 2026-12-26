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
export type LogFacets = { hosts: string[]; containers: string[] };

// LogQuery is one search; "" leaves a filter out.
export type LogQuery = {
  start: string;
  end: string;
  q: string;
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

async function get<T>(path: string): Promise<T> {
  const res = await fetch(base + path, {
    headers: { Accept: "application/json" },
  });
  if (!res.ok) {
    // The session ended. A reload rather than a jump to /login: it passes the
    // hub's sign-in gate, which remembers this page to return to.
    if (res.status === 401) window.location.reload();
    throw new ApiError(res.status, await errorMessage(res));
  }
  return (await res.json()) as T;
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

// getLogs reads a search's newest lines, or with before (the previous page's
// next) the ones older than that.
export function getLogs(query: LogQuery, before?: string): Promise<LogPage> {
  const { fields, ...single } = query;
  const params = new URLSearchParams();
  for (const [name, value] of Object.entries(single)) {
    if (value) params.set(name, value);
  }
  for (const f of fields) params.append("field", f);
  if (before) params.set("before", before);
  return get<LogPage>(`/logs?${params}`);
}

export function getLogFacets(start: string, end: string): Promise<LogFacets> {
  return get<LogFacets>(`/logs/facets?${new URLSearchParams({ start, end })}`);
}
