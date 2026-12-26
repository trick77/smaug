// Patterns: the log lines of a time range counted by kind, what is new first.
// The filters live in the URL as on the Logs page; nothing refetches by itself.
import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import {
  getLogFacets,
  getLogs,
  getPatterns,
  mutePattern,
  unmutePattern,
  type Level,
  type LogLine,
  type Pattern,
  type PatternList,
  type PatternQuery,
} from "../api/client";
import { Dot } from "../components/Dot";
import { Empty } from "../components/Empty";
import { ErrorNote } from "../components/ErrorNote";
import { RelTime } from "../components/RelTime";
import { Link, setQuery, usePageTitle, useQuery } from "../router";
import {
  dayOf,
  exactClockOf,
  levels,
  named,
  noFilters,
  ranges,
  Select,
  Template,
  toError,
} from "./Logs";

const defaultRange = "24h";
const defaultLevel = "warn";
// The URL's word for no level, which stands for the default one there.
const anyLevel = "all";
const shows: { value: PatternQuery["show"]; label: string }[] = [
  { value: "new", label: "New" },
  { value: "all", label: "All" },
  { value: "muted", label: "Muted" },
];
const defaultShow = "all";

// Filters is what the URL says: a query without its point in time.
type Filters = Omit<PatternQuery, "start" | "end"> & { range: string };

// parseFilters reads the URL's query and ignores what it does not know.
function parseFilters(params: URLSearchParams): Filters {
  const level = params.get("level");
  return {
    app: params.get("app") ?? "",
    level:
      level === anyLevel
        ? ""
        : (levels.find((l) => l.value === level)?.value ?? defaultLevel),
    range:
      ranges.find((r) => r.value === params.get("range"))?.value ??
      defaultRange,
    show:
      shows.find((s) => s.value === params.get("show"))?.value ?? defaultShow,
  };
}

function showFilters({ app, level, range, show }: Filters) {
  const params = new URLSearchParams({ app });
  if (level !== defaultLevel) params.set("level", level || anyLevel);
  if (range !== defaultRange) params.set("range", range);
  if (show !== defaultShow) params.set("show", show);
  setQuery(params);
  window.scrollTo(0, 0);
}

function spanOf(range: string): { start: string; end: string } {
  const now = Date.now();
  const ms = ranges.find((r) => r.value === range)!.ms;
  return {
    start: new Date(now - ms).toISOString(),
    end: new Date(now).toISOString(),
  };
}

// Request is one search asked for; its identity tells it from any other.
type Request = { filters: Filters; tick: number };

// Result is the list on screen.
type Result = PatternList & { request: Request; start: string; end: string };

// usePatterns searches whenever filters change and on reload. The previous
// result stays until the next one is there.
function usePatterns(filters: Filters) {
  const [tick, setTick] = useState(0);
  const request = useMemo(() => ({ filters, tick }), [filters, tick]);
  const [result, setResult] = useState<Result>();
  const [failure, setFailure] = useState<{ request: Request; error: Error }>();
  // The search whose answer still counts; all others are dropped.
  const current = useRef(0);

  useEffect(() => {
    const run = ++current.current;
    const { range, ...query } = request.filters;
    const span = spanOf(range);
    getPatterns({ ...query, ...span }).then(
      ({ patterns, truncated }) => {
        if (current.current !== run) return;
        setResult({ patterns, truncated, request, ...span });
        setFailure(undefined);
      },
      (err: unknown) => {
        if (current.current === run)
          setFailure({ request, error: toError(err) });
      },
    );
  }, [request]);

  const reload = useCallback(() => setTick((t) => t + 1), []);
  // A failure of an earlier search is no news about this one.
  const error = failure?.request === request ? failure.error : undefined;
  const fresh = result?.request === request;
  return { result, error, fresh, loading: !fresh && !error, reload };
}

// useApps is the names of the apps that logged in the range. Finding them scans
// all of it, so only another range or a refresh asks again.
function useApps(range: string) {
  const [apps, setApps] = useState<string[]>([]);
  const [tick, setTick] = useState(0);
  useEffect(() => {
    let live = true;
    const { start, end } = spanOf(range);
    getLogFacets(start, end).then(
      (f) => {
        // null: finding them took too long, the known ones stay.
        if (live && f.apps) setApps(f.apps);
      },
      () => {}, // the select keeps its options
    );
    return () => {
      live = false;
    };
  }, [range, tick]);
  return { apps, reload: () => setTick((t) => t + 1) };
}

function FilterBar({
  filters,
  apps,
  busy,
  onReload,
}: {
  filters: Filters;
  apps: string[];
  busy: boolean;
  onReload: () => void;
}) {
  const set = (change: Partial<Filters>) =>
    showFilters({ ...filters, ...change });
  return (
    <form
      className="panel"
      role="search"
      onSubmit={(e) => {
        e.preventDefault();
        onReload();
      }}
    >
      <div className="filters">
        <Select
          label="App"
          value={filters.app}
          all="All apps"
          options={named(apps, filters.app)}
          onChange={(app) => set({ app })}
        />
        <Select
          label="Level"
          value={filters.level}
          all="Any level"
          options={levels}
          onChange={(level) => set({ level: level as Level | "" })}
        />
        <Select
          label="Time range"
          value={filters.range}
          options={ranges}
          onChange={(range) => set({ range })}
        />
        <div
          className="field field-seg"
          role="radiogroup"
          aria-labelledby="show-l"
        >
          <span className="field-l" id="show-l">
            Show
          </span>
          <div className="seg">
            {shows.map((s) => (
              <label key={s.value}>
                <input
                  type="radio"
                  name="show"
                  value={s.value}
                  checked={filters.show === s.value}
                  onChange={() => set({ show: s.value })}
                />
                {s.label}
              </label>
            ))}
          </div>
        </div>
        <button
          type="button"
          className="btn"
          disabled={busy}
          onClick={onReload}
        >
          Refresh
        </button>
      </div>
    </form>
  );
}

// Sparkline draws hits against their own maximum. The words beside it say the
// count, so it is decoration to a screen reader.
function Sparkline({ hits }: { hits: number[] }) {
  const max = Math.max(...hits, 1);
  const step = 92 / Math.max(hits.length - 1, 1);
  const points = hits.map(
    (h, i) =>
      `${+(2 + i * step).toFixed(1)},${+(18 - (16 * h) / max).toFixed(1)}`,
  );
  return (
    <svg viewBox="0 0 96 20" aria-hidden="true">
      <polyline points={points.join(" ")} />
    </svg>
  );
}

const sampleCount = 3;

// Samples is the pattern's newest lines in the list's range.
function Samples({
  id,
  start,
  end,
}: {
  id: string;
  start: string;
  end: string;
}) {
  const [tick, setTick] = useState(0);
  const [state, setState] = useState<{ lines?: LogLine[]; error?: Error }>({});
  const { lines, error } = state;

  useEffect(() => {
    let live = true;
    const query = { ...noFilters, fields: [`pattern=${id}`], start, end };
    getLogs(query, undefined, sampleCount).then(
      (page) => {
        // The hub ends no page inside a timestamp, so there may be more.
        if (live) setState({ lines: page.lines.slice(0, sampleCount) });
      },
      (err: unknown) => {
        if (live) setState((old) => ({ ...old, error: toError(err) }));
      },
    );
    return () => {
      live = false;
    };
  }, [id, start, end, tick]);

  return (
    <>
      <span className="field-l samples-l">Sample lines</span>
      {error && (
        <ErrorNote
          error={error}
          stale={!!lines}
          onRetry={() => {
            setState({ lines });
            setTick(tick + 1);
          }}
        />
      )}
      {!lines && !error && <p className="text-muted">Loading…</p>}
      {lines?.length === 0 && (
        <p className="text-muted">No lines in this range.</p>
      )}
      {lines && lines.length > 0 && (
        <ul className="samples">
          {lines.map((line, i) => {
            const time = new Date(line.time);
            return (
              <li key={i}>
                <time className="r-time" dateTime={line.time}>
                  {dayOf(time)} {exactClockOf(time)}
                </time>
                <span className="r-host">{line.fields.host}</span>
                <span className="r-ctr">{line.fields.container}</span>
                <span className="s-msg">{line.msg}</span>
              </li>
            );
          })}
        </ul>
      )}
    </>
  );
}

const tones = {
  error: "bad",
  warn: "warn",
  info: undefined,
  debug: undefined,
} as const;

function Row({
  pattern: p,
  result,
  stale,
  onMuted,
}: {
  pattern: Pattern;
  result: Result;
  // The next search is running, this is still the previous one's list.
  stale: boolean;
  onMuted: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [sending, setSending] = useState(false);
  // The action that failed: a retry must not turn into the other one when the
  // hub did it and only its answer was lost.
  const [failure, setFailure] = useState<{ mute: boolean; error: Error }>();
  // A new list says what holds now, an error from before it does not.
  const [seen, setSeen] = useState(result);
  if (seen !== result) {
    setSeen(result);
    setFailure(undefined);
  }

  const setMuted = async (mute: boolean) => {
    setSending(true);
    setFailure(undefined);
    try {
      await (mute ? mutePattern(p.id) : unmutePattern(p.id));
      onMuted();
    } catch (err) {
      setFailure({ mute, error: toError(err) });
    } finally {
      setSending(false);
    }
  };
  const toggleMute = () => void setMuted(!p.muted);
  const action = p.muted ? "Unmute" : "Mute";
  // Also until the list says what the click has changed.
  const busy = sending || stale;
  const lines = new URLSearchParams({
    field: `pattern=${p.id}`,
    range: result.request.filters.range,
  });
  return (
    <li
      className={`row${p.level && ` lv-${p.level}`}${p.muted ? " is-muted" : ""}`}
    >
      <div className="prow">
        <button
          type="button"
          className="pline"
          aria-expanded={open}
          onClick={() => setOpen(!open)}
        >
          <span className="p-level">
            <Dot tone={p.level ? tones[p.level] : undefined} />
            {p.level || "none"}
          </span>
          <span
            className={p.raw ? "p-app p-raw" : "p-app"}
            title={p.raw ? `Container ${p.app}` : p.app}
          >
            {p.app}
          </span>
          <span className="p-pat">
            {p.new && <span className="tag tag-new">new</span>}
            {p.muted && <span className="tag">muted</span>}
            {p.raw && <span className="tag">raw</span>}
            <Template text={p.template} />
          </span>
          <span className="p-count">{p.count.toLocaleString("en-US")}</span>
          <span className="p-spark">
            <Sparkline hits={p.hits} />
          </span>
          <span className="p-first">
            <RelTime at={p.firstSeen} />
          </span>
          <span className="p-last">
            {p.lastSeen ? <RelTime at={p.lastSeen} /> : "–"}
          </span>
        </button>
        {p.muted && !open && (
          <div className="pact">
            <button
              type="button"
              className="act"
              aria-label={`Unmute ${p.template}`}
              disabled={busy}
              onClick={toggleMute}
            >
              Unmute
            </button>
          </div>
        )}
      </div>
      {failure && (
        <div className="perror">
          <ErrorNote
            label={failure.mute ? "Could not mute" : "Could not unmute"}
            error={failure.error}
            onRetry={() => void setMuted(failure.mute)}
          />
        </div>
      )}
      {open && (
        <div className="detail">
          <p className="full">
            <Template text={p.template} />
          </p>
          <Samples id={p.id} start={result.start} end={result.end} />
          <div className="pactions">
            <Link className="act" to={`/?${lines}`}>
              View lines
            </Link>
            <button
              type="button"
              className="btn"
              disabled={busy}
              onClick={toggleMute}
            >
              {action}
            </button>
          </div>
        </div>
      )}
    </li>
  );
}

function ListHead({ range }: { range: string }) {
  return (
    <div className="phead" aria-hidden="true">
      <span>Level</span>
      <span>App</span>
      <span>Pattern</span>
      <span className="p-count">Count</span>
      {/* The range in 24 parts. */}
      <span>{range === "24h" ? "Per hour" : "History"}</span>
      <span>First seen</span>
      <span>Last seen</span>
    </div>
  );
}

// ListLoading stands in while there is no list to keep on screen.
function ListLoading({ range }: { range: string }) {
  return (
    <>
      <p className="result">Loading…</p>
      <div className="panel plist" aria-hidden="true">
        <ListHead range={range} />
        {Array.from({ length: 6 }, (_, i) => (
          <div key={i} className="row pline">
            {Array.from({ length: 7 }, (_, c) => (
              <span key={c} className="skeleton" />
            ))}
          </div>
        ))}
      </div>
    </>
  );
}

export function PatternsPage() {
  usePageTitle("Patterns");
  const params = useQuery();
  const filters = useMemo(() => parseFilters(params), [params]);
  const search = usePatterns(filters);
  const facets = useApps(filters.range);
  const { result, error, loading } = search;
  const patterns = result?.patterns ?? [];
  const some = patterns.length > 0;

  return (
    <>
      <h1 className="sr-only">Patterns</h1>
      <FilterBar
        filters={filters}
        apps={facets.apps}
        busy={loading}
        onReload={() => {
          search.reload();
          facets.reload();
        }}
      />
      {error && (
        <div className="mt-4">
          <ErrorNote error={error} onRetry={search.reload} stale={some} />
        </div>
      )}
      {!some && loading && <ListLoading range={filters.range} />}
      {result && some && (
        <>
          <p className="result">
            <span role="status">
              {loading ? (
                "Loading…"
              ) : (
                <>
                  <b>
                    {patterns.length}{" "}
                    {patterns.length === 1 ? "pattern" : "patterns"}
                  </b>
                  &ensp;·&ensp;new first, then by count
                </>
              )}
            </span>
            {!loading && (
              <span>
                {patterns.filter((p) => p.new).length} new&ensp;·&ensp;
                {patterns.filter((p) => p.muted).length} muted
              </span>
            )}
            {!loading && result.truncated && (
              <span className="basis-full">
                Only the first {patterns.length} patterns are shown.
              </span>
            )}
          </p>
          <div className="panel plist">
            <ListHead range={result.request.filters.range} />
            {/* An open row stays open: a mute reloads the list under it. */}
            <ul className={loading ? "stale" : undefined} aria-busy={loading}>
              {patterns.map((p) => (
                <Row
                  key={p.id}
                  pattern={p}
                  result={result}
                  stale={!search.fresh}
                  onMuted={search.reload}
                />
              ))}
            </ul>
          </div>
        </>
      )}
      {!some && search.fresh && (
        <div className="panel mt-4">
          <Empty>
            <b>No patterns match</b>
            Widen the time range or drop a filter.
          </Empty>
        </div>
      )}
    </>
  );
}
