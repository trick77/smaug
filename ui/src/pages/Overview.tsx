// Overview: which app has trouble, and with what. Like the Logs page it loads
// on open, on a change and on reload; nothing refetches by itself.
import { useCallback, useEffect, useMemo, useState } from "react";

import {
  getAppStats,
  getLogHistogram,
  getMessageStats,
  type AppStat,
  type AppStats,
  type MessageStat,
  type MessageStats,
} from "../api/client";
import { Empty } from "../components/Empty";
import { ErrorNote } from "../components/ErrorNote";
import { Histogram, rangeText } from "../components/Histogram";
import { RelTime } from "../components/RelTime";
import { Sparkline } from "../components/Sparkline";
import { Link, navigate, setQuery, usePageTitle, useQuery } from "../router";

// The values are ranges of the Logs page too, the links there rely on it.
const ranges = [
  { value: "1h", label: "1 h", since: "1h" },
  { value: "24h", label: "24 h", since: "24h" },
  { value: "7d", label: "7 d", since: "168h" },
];
type Range = (typeof ranges)[number];
const defaultRange = ranges[1];

// How many messages the section shows, step by step up to the hub's maximum.
const limits = [10, 25, 50, 100];
const appMessages = 6;

const fmt = (n: number) => n.toLocaleString("en-US");

// perStep names a step, "hour" or "2 min": the hub's are whole minutes here.
function perStep(seconds: number): string {
  if (seconds === 3600) return "hour";
  return seconds % 3600 === 0 ? `${seconds / 3600} h` : `${seconds / 60} min`;
}

const logsUrl = (filters: Record<string, string>) =>
  `/?${new URLSearchParams(filters)}`;

// changeOf compares an app's errors with the period before. Clearly louder is
// at least twice as many and at least 10 more.
function changeOf(app: AppStat, previous: boolean) {
  const { errors, prevErrors: before } = app;
  if (app.raw || !previous || (errors === 0 && before === 0))
    return { text: "—", loud: false };
  const loud = errors >= 2 * before && errors - before >= 10;
  if (before === 0) return { text: "new", loud };
  // || turns the -0 of a small decrease into 0.
  const percent = Math.round(((errors - before) / before) * 100) || 0;
  return { text: `${percent > 0 ? "+" : ""}${fmt(percent)} %`, loud };
}

// useLoad loads on mount, whenever load or trigger changes, and on retry. The
// previous data stays until the next is there; an answer to an earlier request
// is dropped.
function useLoad<T>(load: () => Promise<T>, trigger: unknown) {
  const [attempt, setAttempt] = useState(0);
  // Its identity tells one request from any other.
  const request = useMemo(
    () => ({ load, trigger, attempt }),
    [load, trigger, attempt],
  );
  const [result, setResult] = useState<{ request: object; data: T }>();
  const [failure, setFailure] = useState<{ request: object; error: Error }>();
  useEffect(() => {
    let live = true;
    request.load().then(
      (data) => {
        if (live) setResult({ request, data });
      },
      (err: unknown) => {
        const error = err instanceof Error ? err : new Error(String(err));
        if (live) setFailure({ request, error });
      },
    );
    return () => {
      live = false;
    };
  }, [request]);

  const error = failure?.request === request ? failure.error : undefined;
  // Whether data answers an earlier request.
  const stale = result?.request !== request;
  return {
    data: result?.data,
    stale,
    loading: stale && !error,
    error,
    retry: () => setAttempt((n) => n + 1),
  };
}

// The answers with what they were asked for: while the next one loads, the
// rows on screen keep the links and headings of their own range.
type Apps = { range: Range; stats: AppStats };
type Messages = { range: Range; limit: number; stats: MessageStats };

function Skeleton() {
  return (
    <div aria-hidden="true">
      {Array.from({ length: 4 }, (_, i) => (
        <div key={i} className="row oskeleton">
          <span className="skeleton" />
        </div>
      ))}
    </div>
  );
}

// Pattern shows a message with its placeholders in the background.
function Pattern({ text }: { text: string }) {
  return (
    <>
      {text.split(/(<(?:n|ip|id)>)/).map((part, i) =>
        // The odd parts are the matches.
        i % 2 ? (
          <span key={i} className="m-ph">
            {part}
          </span>
        ) : (
          part
        ),
      )}
    </>
  );
}

function MessageRow({
  message,
  range,
  per,
}: {
  message: MessageStat;
  range: Range;
  per: string;
}) {
  const { app, level, pattern } = message;
  return (
    <li className={`row lv-${level}`}>
      <Link className="mline" to={logsUrl({ app, level, range: range.value })}>
        <span className="num m-count">{fmt(message.count)}</span>
        <span className="r-level">{level}</span>
        <span className="m-app" title={app}>
          {app}
        </span>
        <span className="r-msg" title={pattern}>
          {message.new && <span className="tag new">new</span>}
          <Pattern text={pattern} />
        </span>
        <Sparkline
          values={message.buckets}
          tone={level === "error" ? "bad" : "warn"}
          label={`Count per ${per}`}
        />
        <span className="m-seen">
          {message.firstSeen ? <RelTime at={message.firstSeen} /> : "earlier"}
        </span>
        <span className="m-seen">
          <RelTime at={message.lastSeen} />
        </span>
      </Link>
    </li>
  );
}

function MessageList({ data, stale }: { data: Messages; stale: boolean }) {
  const { range, stats } = data;
  const className = stale ? "stale" : undefined;
  if (stats.messages.length === 0)
    return (
      <div className={className}>
        <Empty>No warnings or errors in this range.</Empty>
      </div>
    );
  const per = perStep(stats.stepSeconds);
  return (
    <div className={className} aria-busy={stale}>
      <div className="mhead" aria-hidden="true">
        <span className="num">Count</span>
        <span>Level</span>
        <span>App</span>
        <span>Pattern</span>
        <span>Per {per}</span>
        <span>First seen</span>
        <span>Last seen</span>
      </div>
      {stats.truncated && (
        <p className="more-note">
          Too many different messages to count them all: the counts may be
          incomplete.
        </p>
      )}
      <ul>
        {stats.messages.map((m) => (
          <MessageRow
            key={`${m.app} ${m.level} ${m.pattern}`}
            message={m}
            range={range}
            per={per}
          />
        ))}
      </ul>
    </div>
  );
}

// AppDetail is an open app: its volume over the table's range and its top
// messages, both loaded again with the table.
function AppDetail({ app, apps }: { app: string; apps: Apps }) {
  const { range } = apps;
  const { start, end } = apps.stats;
  const volume = useLoad(
    useCallback(
      () =>
        getLogHistogram(
          {
            start,
            end,
            q: "",
            app: "",
            host: "",
            container: "",
            stream: "",
            level: "",
            fields: [],
            muted: false,
          },
          app,
        ),
      [app, start, end],
    ),
    apps,
  );
  const messages = useLoad(
    useCallback(
      async (): Promise<Messages> => ({
        range,
        limit: appMessages,
        stats: await getMessageStats(range.since, { app, limit: appMessages }),
      }),
      [app, range],
    ),
    apps,
  );
  return (
    <section className="odetail" aria-label={`Details of ${app}`}>
      <div className="odetail-hist">
        {volume.error && (
          <ErrorNote
            error={volume.error}
            onRetry={volume.retry}
            stale={!!volume.data}
          />
        )}
        {volume.data && (
          <div
            className={volume.stale ? "stale" : undefined}
            aria-busy={volume.stale}
          >
            <Histogram
              buckets={volume.data.buckets}
              stepSeconds={volume.data.stepSeconds}
              height={168}
              onSelect={(from, to) =>
                navigate(logsUrl({ app, start: from, end: to }))
              }
            />
          </div>
        )}
      </div>
      <div className="odetail-messages">
        {messages.error && (
          <div className="odetail-error">
            <ErrorNote
              error={messages.error}
              onRetry={messages.retry}
              stale={!!messages.data}
            />
          </div>
        )}
        {messages.data && (
          <MessageList data={messages.data} stale={messages.stale} />
        )}
        {!messages.data && messages.loading && <Skeleton />}
      </div>
      <p className="odetail-foot">
        <Link className="act" to={logsUrl({ app, range: range.value })}>
          Open in Logs
        </Link>
      </p>
    </section>
  );
}

function AppRow({
  app,
  apps,
  open,
  onToggle,
}: {
  app: AppStat;
  apps: Apps;
  open: boolean;
  onToggle: () => void;
}) {
  const { range, stats } = apps;
  const change = changeOf(app, stats.previous);
  const per = perStep(stats.stepSeconds);
  const link = { app: app.app, range: range.value };
  const hosts = app.hosts.join(", ");
  const quiet = (none: boolean) => (none ? " zero" : "");
  return (
    <li
      className={`row orow${change.loud ? " loud" : ""}${open ? " open" : ""}`}
    >
      <div className="oline">
        <button
          type="button"
          className="tog"
          aria-label={`Details of ${app.app}`}
          aria-expanded={open}
          onClick={onToggle}
        >
          <svg width="7" height="10" aria-hidden="true">
            <path
              d="M1 1l4 4-4 4"
              fill="none"
              stroke="currentColor"
              strokeWidth="1.5"
            />
          </svg>
        </button>
        {/* A raw app has no level to filter by: it would find nothing. */}
        <Link
          className="o-app"
          to={logsUrl(app.raw ? link : { ...link, level: "warn" })}
        >
          {app.app}
        </Link>
        <span className="o-hosts" title={hosts}>
          {hosts}
        </span>
        <span className="num o-lines">{fmt(app.lines)}</span>
        {app.raw ? (
          <>
            <span className="o-raw">no levels (raw)</span>
            <Sparkline
              values={app.buckets.map((b) => b.lines)}
              tone="muted"
              label={`Lines per ${per}`}
            />
          </>
        ) : (
          <>
            <span className={`num o-errors${quiet(app.errors === 0)}`}>
              {fmt(app.errors)}
            </span>
            <span className={`num${quiet(app.warns === 0)}`}>
              {fmt(app.warns)}
            </span>
            <Sparkline
              values={app.buckets.map((b) => b.errors)}
              floor={10}
              label={`Errors per ${per}`}
            />
          </>
        )}
        <span className={`o-change${quiet(change.text === "—")}`}>
          {change.text === "new" ? (
            <span className="tag new">new</span>
          ) : (
            change.text
          )}
        </span>
        <span className={`o-last${quiet(!app.lastError || app.raw)}`}>
          {app.lastError && !app.raw ? <RelTime at={app.lastError} /> : "—"}
        </span>
      </div>
      {open && <AppDetail app={app.app} apps={apps} />}
    </li>
  );
}

function AppTable({
  apps,
  stale,
  loading,
  open,
  onOpen,
}: {
  apps: Apps;
  stale: boolean;
  loading: boolean;
  // The app whose details show.
  open: string;
  onOpen: (app: string) => void;
}) {
  const { range, stats } = apps;
  const count = stats.apps.length;
  return (
    <>
      <p className="result">
        <span role="status">
          {loading ? (
            "Loading…"
          ) : (
            <>
              <b>
                {count} {count === 1 ? "app" : "apps"}
              </b>
              &ensp;·&ensp;most errors first
              {!stats.previous && (
                <>&ensp;·&ensp;no earlier period to compare with</>
              )}
            </>
          )}
        </span>
        <span>{rangeText(new Date(stats.start), new Date(stats.end))}</span>
      </p>
      <div className="panel">
        {count === 0 ? (
          <Empty>
            <b>No app logged in this range</b>
            Choose a longer one.
          </Empty>
        ) : (
          <div className={stale ? "stale" : undefined} aria-busy={stale}>
            <div className="ohead" aria-hidden="true">
              <span />
              <span>App</span>
              <span>Hosts</span>
              <span className="num">Lines</span>
              <span className="num">Errors ↓</span>
              <span className="num">Warnings</span>
              <span>Per {perStep(stats.stepSeconds)}</span>
              <span>vs. previous {range.label}</span>
              <span>Last error</span>
            </div>
            <ul>
              {stats.apps.map((a) => (
                <AppRow
                  key={a.app}
                  app={a}
                  apps={apps}
                  open={a.app === open}
                  onToggle={() => onOpen(a.app === open ? "" : a.app)}
                />
              ))}
            </ul>
          </div>
        )}
      </div>
    </>
  );
}

function TopMessages({
  range,
  app,
  names,
  tick,
  onApp,
}: {
  range: Range;
  // "" is all apps.
  app: string;
  names: string[];
  // Changes on reload.
  tick: number;
  onApp: (app: string) => void;
}) {
  // Another app or range starts with the shortest list again.
  const list = `${range.value} ${app}`;
  const [more, setMore] = useState({ list, limit: limits[0] });
  const limit = more.list === list ? more.limit : limits[0];
  const { data, stale, loading, error, retry } = useLoad(
    useCallback(
      async (): Promise<Messages> => ({
        range,
        limit,
        stats: await getMessageStats(range.since, { app, limit }),
      }),
      [range, app, limit],
    ),
    tick,
  );
  // A list shorter than asked for is all there is.
  const next =
    data && data.stats.messages.length >= data.limit
      ? limits.find((l) => l > data.limit)
      : undefined;
  const options = app && !names.includes(app) ? [...names, app] : [...names];
  return (
    <section aria-label="Top messages">
      <div className="sec-head">
        <div>
          <h2 className="sec-title">Top messages</h2>
          <p className="sec-sub">errors and warnings, most frequent first</p>
        </div>
        <label className="field">
          <span className="field-l">App</span>
          <select
            className={app ? "ctl on" : "ctl"}
            value={app}
            onChange={(e) => onApp(e.target.value)}
          >
            <option value="">All apps</option>
            {options.sort().map((name) => (
              <option key={name}>{name}</option>
            ))}
          </select>
        </label>
      </div>
      {error && <ErrorNote error={error} onRetry={retry} stale={!!data} />}
      {(data || loading) && (
        <div className="panel">
          {data ? <MessageList data={data} stale={stale} /> : <Skeleton />}
          {next && (
            <div className="older">
              <button
                type="button"
                className="btn"
                disabled={stale}
                onClick={() => setMore({ list, limit: next })}
              >
                Show more
              </button>
            </div>
          )}
        </div>
      )}
    </section>
  );
}

export function OverviewPage() {
  usePageTitle("Overview");
  const params = useQuery();
  const range =
    ranges.find((r) => r.value === params.get("range")) ?? defaultRange;
  const [tick, setTick] = useState(0);
  const apps = useLoad(
    useCallback(
      async (): Promise<Apps> => ({
        range,
        stats: await getAppStats(range.since),
      }),
      [range],
    ),
    tick,
  );
  const set = (name: string, value: string) => {
    const next = new URLSearchParams(params);
    next.set(name, value);
    setQuery(next);
  };

  return (
    <>
      <h1 className="sr-only">Overview</h1>
      <div className="panel">
        <div className="filters">
          <div className="field">
            <span className="field-l">Time range</span>
            <div className="seg-ctl" role="group" aria-label="Time range">
              {ranges.map((r) => (
                <button
                  key={r.value}
                  type="button"
                  className={r === range ? "on" : undefined}
                  aria-pressed={r === range}
                  onClick={() => {
                    if (r !== range)
                      set("range", r === defaultRange ? "" : r.value);
                  }}
                >
                  {r.label}
                </button>
              ))}
            </div>
          </div>
          <button
            type="button"
            className="btn"
            disabled={apps.loading}
            onClick={() => setTick((t) => t + 1)}
          >
            Refresh
          </button>
        </div>
      </div>
      {apps.error && (
        <div className="mt-4">
          <ErrorNote
            error={apps.error}
            onRetry={apps.retry}
            stale={!!apps.data}
          />
        </div>
      )}
      {apps.data && (
        <AppTable
          apps={apps.data}
          stale={apps.stale}
          loading={apps.loading}
          open={params.get("open") ?? ""}
          onOpen={(app) => set("open", app)}
        />
      )}
      {!apps.data && apps.loading && (
        <>
          <p className="result">Loading…</p>
          <div className="panel">
            <Skeleton />
          </div>
        </>
      )}
      <TopMessages
        range={range}
        app={params.get("app") ?? ""}
        names={apps.data?.stats.apps.map((a) => a.app) ?? []}
        tick={tick}
        onApp={(app) => set("app", app)}
      />
    </>
  );
}
