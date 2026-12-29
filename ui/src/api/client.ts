// The hub's JSON API.
import { forgetAll } from "../load";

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
  // Not always on: being stale is expected of it.
  intermittent: boolean;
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
  // "" for a line without a known level, as many raw ones are.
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
// apps are named as getAppStats names them, the filter for one is ownapp.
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
  // Leave out the lines of ignored problems.
  muted: boolean;
};

// ProblemState is what the user made of a problem; new waits for a decision.
export type ProblemState = "new" | "known" | "done" | "ignored";

// Problem is the log lines of one kind: an app, a level and a message whose
// variables do not count.
export type Problem = {
  id: string;
  state: ProblemState;
  // The container's name for a raw line, without a one-off run's suffix.
  app: string;
  hosts: string[];
  level: Level | "";
  // The message with <*> where its lines differ.
  template: string;
  // Its newest line of the last 7 days and when that was, null without one.
  line: string | null;
  lastSeen: string | null;
  // When it began, or came back.
  since: string;
  // When it was called done, null when it was not. A new one with it is back.
  doneAt: string | null;
  // Its lines in the last 24 hours, and the same per half hour, oldest first.
  count: number;
  hits: number[];
  // A group stands for other problems merged into it, members is how many.
  group: boolean;
  members: number;
  // The template's last word is only where the message was cut off.
  cut: boolean;
};

// ProblemRef is the problem of a line's pattern id: the group's when it is
// merged into one.
export type ProblemRef = Pick<
  Problem,
  "id" | "state" | "app" | "level" | "template" | "cut" | "group"
> & {
  // false for the one that takes an app's messages past the limit: they have
  // nothing in common.
  groupable: boolean;
};

// GroupResult is a group, or the one a dry run would make.
export type GroupResult = {
  id: string;
  template: string;
  members: number;
  // Not always the problem's it was made from: the group may be a problem that
  // was there already.
  state: ProblemState;
};

export type ProblemList = {
  // Errors first, then the latest.
  new: Problem[];
  // With lines in the last 24 hours, most first.
  known: Problem[];
  // Nobody can tell whether these are errors.
  noLevel: Problem[];
  ignored: Problem[];
  // Every group whatever its state, by app and rule. One in another list is
  // there too.
  groups: Problem[];
  // The id asked for, "" without one, and its problem, whatever its state: the
  // group's when it is merged into one, null when there is none.
  askedId: string;
  asked: Problem | null;
  // There are more than the hub lists.
  truncated: boolean;
  // The log store was too slow: some lack their line, hosts and hits.
  incomplete: boolean;
  // The log store could not count: every count is 0 and says nothing.
  uncounted: boolean;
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
    if (res.status === 401) {
      forgetAll();
      window.location.reload();
    }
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

// setHostIntermittent marks a host as not always on, or takes the mark away.
export async function setHostIntermittent(
  name: string,
  on: boolean,
): Promise<void> {
  await send(`/hosts/${encodeURIComponent(name)}/intermittent`, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ intermittent: on }),
  });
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

// getProblems lists the problems, and with an id that one too.
export function getProblems(id: string): Promise<ProblemList> {
  return get<ProblemList>(
    `/problems${id && `?${new URLSearchParams({ id })}`}`,
  );
}

export function getProblem(id: string): Promise<ProblemRef> {
  return get<ProblemRef>(`/problems/${encodeURIComponent(id)}`);
}

// getProblemCount is how many wait for a decision.
export async function getProblemCount(): Promise<number> {
  return (await get<{ new: number }>("/problems/count")).new;
}

// setProblemState decides on a problem. returned makes a new one again one that
// was done and came back.
export async function setProblemState(
  id: string,
  state: ProblemState,
  returned?: { doneAt: string; returnedAt: string },
): Promise<void> {
  await send(`/problems/${encodeURIComponent(id)}/state`, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ state, ...returned }),
  });
}

// groupProblem merges the problems that differ from this one only in some words
// of its template, given by their index when it is split at its spaces. A dry
// run only says what that would make.
export async function groupProblem(
  id: string,
  words: number[],
  dryRun: boolean,
): Promise<GroupResult> {
  const res = await send(`/problems/${encodeURIComponent(id)}/group`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ words, dryRun }),
  });
  return (await res.json()) as GroupResult;
}

export async function ungroupProblem(id: string): Promise<void> {
  await send(`/problems/${encodeURIComponent(id)}/group`, { method: "DELETE" });
}

// getLogHistogram counts all lines of a search, over exactly its range.
export function getLogHistogram(query: LogQuery): Promise<LogHistogram> {
  return get<LogHistogram>(`/logs/histogram?${searchParams(query)}`);
}

// getAppStats counts every app's lines since a duration ago, such as "24h".
export function getAppStats(since: string): Promise<AppStats> {
  return get<AppStats>(`/stats/apps?${new URLSearchParams({ since })}`);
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

export type StatsRange = "24h" | "7d" | "30d";

// LevelTotals is how many lines there are of each level, none those without a
// known one.
export type LevelTotals = {
  error: number;
  warn: number;
  info: number;
  debug: number;
  none: number;
};

// VolumeStats is how many lines were logged over time and by whom, counted in
// the log store.
export type VolumeStats = {
  // The chosen range, RFC 3339.
  start: string;
  end: string;
  // 1800, 7200 or 43200, by range.
  stepSeconds: number;
  // How many buckets lie before start, so that a moving line is full from
  // there on: 4, 12 or 14.
  leadSteps: number;
  // leadSteps and then the range's, oldest first.
  buckets: HistogramBucket[];
  // Whole hours, whatever the range starts at: the last 7 days for 24h and 7d,
  // 28 days for 30d.
  hourly: { start: string; buckets: HistogramBucket[] };
  // Every app and host with lines in the range, most lines first.
  apps: ({ app: string } & LevelTotals)[];
  hosts: ({ host: string } & LevelTotals)[];
};

// Delay is how long lines took from their timestamp until they were stored.
export type Delay = {
  // The median and the 95th percentile, null without lines.
  p50Ms: number | null;
  p95Ms: number | null;
  // One of them is above what the hub measures: it is at least the number
  // given.
  over: boolean;
};

// SystemStats is how the hub, its agents and the log store are doing.
export type SystemStats = {
  // migration is the number of the database's newest one.
  hub: { version: string; startedAt: string; migration: number };
  // As last read, at at; null when it never was.
  logStore: {
    at: string;
    version: string;
    bytes: number;
    lines: number;
    retentionSeconds: number;
    maxBytes: number;
  } | null;
  // lastSeen is null for a host that never reported.
  agents: { host: string; version: string; lastSeen: string | null }[];
  hosts: { reporting: number; total: number; containers: number };
  patterns: {
    total: number;
    withLevel: number;
    muted: number;
    new24h: number;
    // First seen per hour over 30 days, oldest first.
    newHourly: { start: string; counts: number[] };
  };
  // Since when the hub measures what follows, null before the first sample.
  samplesSince: string | null;
  // linesPerSecond is the mean over the running 10-minute interval and the one
  // before, so of the last 10 to 20 minutes; recent has one mean per interval
  // of the last 6 hours, oldest first.
  rate: { linesPerSecond: number; recent: number[] };
  // The agents' requests, over the same times as rate.
  requests: { perMinute: number; recent: number[] };
  // One per step of the range, oldest first.
  delay: ({ time: string } & Delay)[];
  // Over the whole range.
  delayTotal: Delay;
  // The log store's size, one per day over 30 days, oldest first.
  storage: { time: string; bytes: number }[];
  // The last 24 hours.
  pipeline: {
    batchesAccepted: number;
    batchesRefused: number;
    lines: number;
    // Delivered again and dropped.
    duplicates: number;
    // Lines the agents took a secret out of, about.
    masked: number;
    // Lines in the common log format, and the others.
    ecs: number;
    raw: number;
    notifySent: number;
    notifyFailed: number;
  };
};

export function getVolumeStats(range: StatsRange): Promise<VolumeStats> {
  return get<VolumeStats>(`/stats/volume?${new URLSearchParams({ range })}`);
}

export function getSystemStats(range: StatsRange): Promise<SystemStats> {
  return get<SystemStats>(`/stats/system?${new URLSearchParams({ range })}`);
}

// NotificationChannel is one place notifications go to. Its URL holds secrets
// and stays in the hub.
export type NotificationChannel = {
  // The service, such as "pushover".
  type: string;
  label: string;
  on: boolean;
};

export async function getNotificationChannels(): Promise<
  NotificationChannel[]
> {
  return (
    await get<{ channels: NotificationChannel[] }>("/settings/notifications")
  ).channels;
}

// sendTestNotification sends a message to every channel that is on and answers
// with the labels of those it reached and those it did not.
export async function sendTestNotification(): Promise<{
  sent: string[];
  failed: string[];
}> {
  const res = await send("/settings/notifications/test", { method: "POST" });
  return (await res.json()) as { sent: string[]; failed: string[] };
}

export function getLogFacets(start: string, end: string): Promise<LogFacets> {
  return get<LogFacets>(`/logs/facets?${new URLSearchParams({ start, end })}`);
}
