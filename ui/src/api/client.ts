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
  // The templates of the pattern ids in the lines' field "pattern" and in the
  // search's field filters. An id the hub does not know is left out.
  patterns: Record<string, string>;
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
  // An app as getAppStats names it: only the lines counted there, where app
  // also finds other apps' in a container of its name.
  ownapp?: string;
  host: string;
  container: string;
  stream: string;
  // This level and above.
  level: Level | "";
  // Exact field filters, each name=value.
  fields: string[];
  // Leave out the lines of muted patterns.
  muted: boolean;
};

// Pattern is the log lines of one kind: an app, a level and a message with its
// variables masked as <*>.
export type Pattern = {
  id: string;
  // The container's name when raw, without a one-off run's suffix.
  app: string;
  // Not in the common log format.
  raw: boolean;
  level: Level | "";
  template: string;
  firstSeen: string;
  // Its newest line in the range, null without one.
  lastSeen: string | null;
  // Its lines in the range.
  count: number;
  // First seen in the range.
  new: boolean;
  muted: boolean;
  // count over the range in 24 equal steps, oldest first.
  hits: number[];
};

export type PatternList = {
  patterns: Pattern[];
  // There are more than the hub lists.
  truncated: boolean;
};

export type PatternQuery = {
  start: string;
  end: string;
  app: string;
  // This level and above, "" for any. One without a level always shows.
  level: Level | "";
  show: "all" | "new" | "muted";
};

// HistogramBucket is one step's lines by level, none those without a known one.
export type HistogramBucket = {
  // The step's start, RFC 3339.
  time: string;
  error: number;
  warn: number;
  info: number;
  debug: number;
  none: number;
};

// LogHistogram is how many lines a search finds over time.
export type LogHistogram = {
  start: string;
  end: string;
  stepSeconds: number;
  // Every step of the range, oldest first.
  buckets: HistogramBucket[];
};

// AppStat is one app's lines in a time range.
export type AppStat = {
  app: string;
  hosts: string[];
  // Its lines carry no level: errors and warns say nothing about it.
  raw: boolean;
  lines: number;
  errors: number;
  warns: number;
  // In the period of the same length before.
  prevErrors: number;
  // null when there was none in the range.
  lastError: string | null;
  buckets: { time: string; errors: number; warns: number; lines: number }[];
};

export type AppStats = {
  start: string;
  end: string;
  stepSeconds: number;
  // Whether there is a period before to compare with.
  previous: boolean;
  apps: AppStat[];
};

// MessageStat is a pattern with lines in the range.
export type MessageStat = {
  id: string;
  // The template, with <*> where the messages differ.
  pattern: string;
  level: "warn" | "error";
  app: string;
  count: number;
  // Not seen in the period before.
  new: boolean;
  firstSeen: string | null;
  lastSeen: string;
  // The count per step.
  buckets: number[];
};

export type MessageStats = {
  start: string;
  end: string;
  stepSeconds: number;
  // Whether there is a period before to compare with.
  previous: boolean;
  messages: MessageStat[];
  // How many more there would be, were they not muted.
  muted?: number;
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

function searchParams(
  { fields, muted, ...single }: LogQuery,
  extra: Record<string, string> = {},
): URLSearchParams {
  const params = new URLSearchParams();
  // Without a level the hub answers warn and above.
  const all = { ...single, level: single.level || "all", ...extra };
  for (const [name, value] of Object.entries(all)) {
    if (value) params.set(name, value);
  }
  for (const f of fields) params.append("field", f);
  if (muted) params.set("muted", "hide");
  return params;
}

// getLogs reads a search's newest lines, or with before (the previous page's
// next) the ones older than that. A page may be longer than limit: it never
// ends inside a timestamp.
export function getLogs(
  query: LogQuery,
  before?: string,
  limit = pageSize,
): Promise<LogPage> {
  // The hub's own page is shorter.
  const params = searchParams(query, { limit: String(limit) });
  if (before) params.set("before", before);
  return get<LogPage>(`/logs?${params}`);
}

export function getPatterns(query: PatternQuery): Promise<PatternList> {
  const { app, level, ...rest } = query;
  // Without a level the hub answers warn and above.
  const params = new URLSearchParams({ ...rest, level: level || "all" });
  if (app) params.set("app", app);
  return get<PatternList>(`/patterns?${params}`);
}

const mutePath = (id: string) => `/patterns/${encodeURIComponent(id)}/mute`;

export async function mutePattern(id: string): Promise<void> {
  await send(mutePath(id), { method: "PUT" });
}

export async function unmutePattern(id: string): Promise<void> {
  await send(mutePath(id), { method: "DELETE" });
}

// getLogHistogram counts all lines of a search, over exactly its range.
export function getLogHistogram(query: LogQuery): Promise<LogHistogram> {
  return get<LogHistogram>(`/logs/histogram?${searchParams(query)}`);
}

// getAppStats counts every app's lines since a duration ago, such as "24h".
export function getAppStats(since: string): Promise<AppStats> {
  return get<AppStats>(`/stats/apps?${new URLSearchParams({ since })}`);
}

// getMessageStats is the most frequent warnings and errors since a duration
// ago, of all apps or of one.
export function getMessageStats(
  since: string,
  { app, limit }: { app?: string; limit?: number } = {},
): Promise<MessageStats> {
  const params = new URLSearchParams({ since });
  if (app) params.set("app", app);
  if (limit) params.set("limit", String(limit));
  return get<MessageStats>(`/stats/messages?${params}`);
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
