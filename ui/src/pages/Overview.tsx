// Overview, the start page: the key figures, the problems that wait for a
// decision, and which app logs how much. It loads on open, on a change, on
// Refresh, and by itself every half minute while its tab is in view: then the
// figures change where they stand, but no row moves, and new problems wait to
// be shown. A decision moves its row here. Its three parts load and fail apart.
import { useCallback, useEffect, useState } from "react";

import {
  getAppStats,
  getLogHistogram,
  getProblems,
  type AppStat,
  type AppStats,
} from "../api/client";
import { Empty } from "../components/Empty";
import { ErrorNote } from "../components/ErrorNote";
import { Flash } from "../components/Flash";
import { Histogram, rangeText } from "../components/Histogram";
import { KeyFigures, useKeyFigures } from "../components/KeyFigures";
import { Problems, useDecisions } from "../components/Problems";
import { RelTime } from "../components/RelTime";
import { Sparkline } from "../components/Sparkline";
import { usePoll } from "../data";
import { useLoad, useSettled } from "../load";
import { problemsChanged, problemsKind } from "../problemCount";
import {
  Link,
  logsUrl,
  navigate,
  setQuery,
  usePageTitle,
  useQuery,
} from "../router";
import { rememberSize, sizeOf } from "../sizes";

// The values are ranges of the Logs page too, the links there rely on it.
// stepSeconds is the hub's in the range: the head is the same before the
// answer.
const ranges = [
  { value: "1h", label: "1 h", since: "1h", stepSeconds: 120 },
  { value: "24h", label: "24 h", since: "24h", stepSeconds: 3600 },
  { value: "7d", label: "7 d", since: "168h", stepSeconds: 21_600 },
];
type Range = (typeof ranges)[number];
const defaultRange = ranges[1];

const fmt = (n: number) => n.toLocaleString("en-US");

// perStep names a step, "hour" or "2 min": the hub's are whole minutes here.
function perStep(seconds: number): string {
  if (seconds === 3600) return "hour";
  return seconds % 3600 === 0 ? `${seconds / 3600} h` : `${seconds / 60} min`;
}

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

// The answer with what it was asked for: while the next one loads, the rows on
// screen keep the links and headings of their own range.
type Apps = { range: Range; stats: AppStats };

// silent is an app that logged nothing in the range.
const silent = (a: AppStat): AppStat => ({
  ...a,
  lines: 0,
  errors: 0,
  warns: 0,
  prevErrors: 0,
  lastError: null,
  buckets: a.buckets.map((b) => ({ ...b, errors: 0, warns: 0, lines: 0 })),
});

// ShownApps is what the table shows. asked is whether the user asked for it,
// more whether there are apps that are not in it yet.
type ShownApps = Apps & { asked: boolean; more: boolean };

const showApps = (apps: Apps): ShownApps => ({
  ...apps,
  asked: true,
  more: false,
});

// settleApps brings an answer nobody asked for into the table: the rows keep
// their places, and no app is added.
function settleApps(shown: ShownApps, next: Apps): ShownApps {
  const left = new Map(next.stats.apps.map((a) => [a.app, a]));
  const kept = shown.stats.apps.map((old) => {
    const a = left.get(old.app);
    left.delete(old.app);
    return a ?? silent(old);
  });
  return {
    ...next,
    stats: { ...next.stats, apps: kept },
    asked: false,
    more: left.size > 0,
  };
}

function AppHead({
  range,
  stepSeconds,
}: {
  range: Range;
  stepSeconds: number;
}) {
  return (
    <div className="ohead" aria-hidden="true">
      <span />
      <span>App</span>
      <span>Hosts</span>
      <span className="num">Lines</span>
      <span className="num">Errors ↓</span>
      <span className="num">Warnings</span>
      <span>Per {perStep(stepSeconds)}</span>
      <span>vs. previous {range.label}</span>
      <span>Last error</span>
      <span>Problems</span>
    </div>
  );
}

// How many rows the table had last time.
const rowsName = "apps";

// AppsLoading stands in for the table, as high as it was last time.
function AppsLoading({ range, open }: { range: Range; open: boolean }) {
  const [rows] = useState(() => Math.min(200, sizeOf(rowsName, 8)));
  return (
    <>
      <AppHead range={range} stepSeconds={range.stepSeconds} />
      <div aria-hidden="true">
        {Array.from({ length: Math.max(1, rows) }, (_, i) => (
          <div key={i} className="row orow">
            <div className="oline sk">
              <span />
              <span
                className="skeleton"
                style={{ width: `${50 + ((i * 37) % 40)}%` }}
              />
              <span className="skeleton" style={{ width: "60%" }} />
              <span />
              <span />
              <span />
              <span className="skeleton" />
            </div>
          </div>
        ))}
        {open && (
          <div className="odetail">
            <div className="odetail-hist" />
          </div>
        )}
      </div>
    </>
  );
}

// AppDetail is an open app: its volume over the table's range, loaded again
// with the table.
function AppDetail({ app, apps }: { app: string; apps: ShownApps }) {
  const { range } = apps;
  const { start, end } = apps.stats;
  const volume = useLoad(
    useCallback(
      async () => ({
        range,
        ...(await getLogHistogram({
          start,
          end,
          q: "",
          app: "",
          ownapp: app,
          host: "",
          container: "",
          stream: "",
          level: "",
          fields: [],
          muted: false,
        })),
      }),
      [app, range, start, end],
    ),
    apps,
    "",
    "",
    apps.asked,
  );
  const otherRange = !!volume.data && volume.data.range !== range;
  return (
    <section className="odetail" aria-label={`Details of ${app}`}>
      <div className="odetail-hist">
        {volume.error && (
          <ErrorNote
            error={volume.error}
            onRetry={volume.retry}
            onHide={volume.hide}
            stale={!!volume.data}
            recovered={volume.recovered}
          />
        )}
        {volume.data && (
          <div
            className={otherRange ? "stale" : undefined}
            aria-busy={otherRange}
          >
            <Histogram
              buckets={volume.data.buckets}
              stepSeconds={volume.data.stepSeconds}
              height={168}
              onSelect={(from, to) =>
                navigate(logsUrl({ ownapp: app, start: from, end: to }))
              }
            />
          </div>
        )}
      </div>
      <p className="odetail-foot">
        {volume.late && (
          <span className="odetail-late" title={volume.late.message}>
            The chart could not be refreshed.
          </span>
        )}
        <Link className="act" to={logsUrl({ ownapp: app, range: range.value })}>
          Open in Logs
        </Link>
      </p>
    </section>
  );
}

function AppRow({
  app,
  apps,
  problems,
  open,
  onToggle,
  onProblems,
}: {
  app: AppStat;
  apps: ShownApps;
  // How many new ones it has, undefined while nobody knows.
  problems: number | undefined;
  open: boolean;
  onToggle: () => void;
  onProblems: () => void;
}) {
  const { range, stats } = apps;
  const change = changeOf(app, stats.previous);
  const per = perStep(stats.stepSeconds);
  const link = { ownapp: app.app, range: range.value };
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
        <span className="num o-lines">
          <Flash of={range.value}>{fmt(app.lines)}</Flash>
        </span>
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
              <Flash of={range.value}>{fmt(app.errors)}</Flash>
            </span>
            <span className={`num${quiet(app.warns === 0)}`}>
              <Flash of={range.value}>{fmt(app.warns)}</Flash>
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
            <span className="tag tag-new">new</span>
          ) : (
            change.text
          )}
        </span>
        <span className={`o-last${quiet(!app.lastError || app.raw)}`}>
          {app.lastError && !app.raw ? <RelTime at={app.lastError} /> : "—"}
        </span>
        {problems ? (
          <button
            type="button"
            className="act o-problems"
            aria-label={`${problems} new in ${app.app}`}
            onClick={onProblems}
          >
            {problems} new
          </button>
        ) : (
          <span className="o-last zero">—</span>
        )}
      </div>
      {open && <AppDetail app={app.app} apps={apps} />}
    </li>
  );
}

function AppTable({
  apps,
  stale,
  problemsOf,
  open,
  onOpen,
  onProblems,
}: {
  apps: ShownApps;
  stale: boolean;
  problemsOf: (app: string) => number | undefined;
  // The app whose details show.
  open: string;
  onOpen: (app: string) => void;
  onProblems: (app: string) => void;
}) {
  const { range, stats } = apps;
  useEffect(() => rememberSize(rowsName, stats.apps.length));
  if (stats.apps.length === 0)
    return (
      <Empty>
        <b>No app logged in this range</b>
        Choose a longer one.
      </Empty>
    );
  return (
    <div className={stale ? "stale" : undefined} aria-busy={stale}>
      <AppHead range={range} stepSeconds={stats.stepSeconds} />
      <ul>
        {stats.apps.map((a) => (
          <AppRow
            key={a.app}
            app={a}
            apps={apps}
            problems={problemsOf(a.app)}
            open={a.app === open}
            onToggle={() => onOpen(a.app === open ? "" : a.app)}
            onProblems={() => onProblems(a.app)}
          />
        ))}
      </ul>
    </div>
  );
}

// AppsSub is the line below the section's title.
function AppsSub({ stats }: { stats: AppStats }) {
  const count = stats.apps.filter((a) => a.lines > 0).length;
  return (
    <>
      {count} {count === 1 ? "app" : "apps"}, most errors first&ensp;·&ensp;
      {rangeText(new Date(stats.start), new Date(stats.end))}
      {!stats.previous && <>&ensp;·&ensp;no earlier period to compare with</>}
    </>
  );
}

export function OverviewPage() {
  usePageTitle("Overview");
  const params = useQuery();
  const range =
    ranges.find((r) => r.value === params.get("range")) ?? defaultRange;
  const asked = params.get("problem") ?? "";
  const [tick, setTick] = useState(0);
  const problems = useDecisions(
    useLoad(
      useCallback(() => getProblems(asked), [asked]),
      tick,
      problemsKind,
      asked,
    ),
  );
  const apps = useLoad(
    useCallback(
      async (): Promise<Apps> => ({
        range,
        stats: await getAppStats(range.since),
      }),
      [range],
    ),
    tick,
    "apps",
    range.value,
  );
  const { shown, show } = useSettled(apps, showApps, settleApps);
  // Another range is loading.
  const otherRange = !!shown && shown.range !== range;
  const figures = useKeyFigures(tick);
  const parts = [problems, apps, figures.today, figures.system];
  usePoll(() => {
    if (!problems.loading) problemsChanged();
    parts.forEach((part) => part.refresh());
  }, tick);
  // The page is as old as its oldest part.
  const at = Math.min(...parts.flatMap((part) => part.at ?? []));
  const set = (name: string, value: string) => {
    const next = new URLSearchParams(params);
    next.set(name, value);
    setQuery(next);
  };

  return (
    <div className="ov">
      <KeyFigures figures={figures} />
      <Problems
        problems={problems}
        app={params.get("app") ?? ""}
        asked={asked}
        busy={parts.some((part) => part.busy)}
        at={problems.data && at}
        late={parts.find((part) => part.late)?.late}
        more={shown?.more}
        onMore={show}
        onApp={(app) => set("app", app)}
        onRefresh={() => {
          setTick((t) => t + 1);
          problemsChanged();
        }}
      />
      <section className="ov-apps" aria-label="Apps">
        <div className="sec-head">
          <div>
            <h2 className="sec-title">Apps</h2>
            <p className="sec-sub">
              {/* What it says is announced with another range, not with every
                  refresh. */}
              <span role="status" className="sr-only">
                {apps.busy && (!shown || otherRange) && "Loading…"}
              </span>
              {shown ? <AppsSub stats={shown.stats} /> : <>&nbsp;</>}
            </p>
          </div>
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
        </div>
        {apps.error && (
          <ErrorNote
            error={apps.error}
            onRetry={apps.retry}
            onHide={apps.hide}
            stale={!!shown}
            recovered={apps.recovered}
            label="Could not load the apps"
          />
        )}
        {(shown || !apps.error) && (
          <div className="panel">
            {shown ? (
              <AppTable
                apps={shown}
                stale={otherRange}
                problemsOf={(app) =>
                  problems.data?.new.filter(
                    (p) => p.app === app && !problems.gone.has(p),
                  ).length
                }
                open={params.get("open") ?? ""}
                onOpen={(app) => set("open", app)}
                onProblems={(app) => {
                  set("app", app);
                  document
                    .querySelector(".ov-problems")
                    ?.scrollIntoView?.({ block: "start" });
                }}
              />
            ) : (
              <AppsLoading range={range} open={params.has("open")} />
            )}
          </div>
        )}
      </section>
    </div>
  );
}
