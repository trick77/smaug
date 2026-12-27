// Statistics: how much is logged, and how Smaug itself is doing. Like the
// Overview it loads on open, on a change and on reload; nothing refetches by
// itself. The log store's counts and the hub's own figures fail apart.
import { useCallback, useId, useState, type ReactNode } from "react";

import {
  getSystemStats,
  getVolumeStats,
  type LevelTotals,
  type StatsRange,
  type SystemStats,
  type VolumeStats,
} from "../api/client";
import { Cell } from "../components/Cell";
import { AreaChart } from "../components/charts/AreaChart";
import { ColumnChart } from "../components/charts/ColumnChart";
import { Heatmap } from "../components/charts/Heatmap";
import { LineChart } from "../components/charts/LineChart";
import { RankBars, type RankColumn } from "../components/charts/RankBars";
import { StatTile, TileSpark } from "../components/charts/StatTile";
import { VolumeChart, type MovingLine } from "../components/charts/VolumeChart";
import { Empty } from "../components/Empty";
import { ErrorNote } from "../components/ErrorNote";
import { pad, rangeText } from "../components/Histogram";
import { formatDateTime, RelTime } from "../components/RelTime";
import { sep, setQuery, usePageTitle, useQuery } from "../router";
import {
  bytesText,
  commonVersion,
  compact,
  durationText,
  foldLocalDays,
  foldWeekHour,
  full,
  lastOf,
  levels,
  linesToday,
  median,
  percentText,
  rateText,
  shareOf,
  signedText,
  spanText,
  sum,
  topWithOther,
  totalOf,
  uptimeText,
  wholePercent,
  type LevelKey,
} from "../stats";
import { useLoad } from "./Overview";

// stepSeconds and leadSteps are the hub's in the range: the texts are the same
// before the answer, or the controls below them would jump.
const ranges: {
  value: StatsRange;
  label: string;
  days: string;
  stepSeconds: number;
  leadSteps: number;
}[] = [
  { value: "24h", label: "24 h", days: "7 d", stepSeconds: 1800, leadSteps: 4 },
  { value: "7d", label: "7 d", days: "7 d", stepSeconds: 7200, leadSteps: 12 },
  {
    value: "30d",
    label: "30 d",
    days: "28 d",
    stepSeconds: 43_200,
    leadSteps: 14,
  },
];
type Range = (typeof ranges)[number];
const defaultRange = ranges[1];

const topRows = 8;
const dayMs = 86_400_000;
const minGrowthDays = 20 / 24;

// The answers with what they were asked for: while the next one loads, the
// charts on screen keep the names and links of their own range.
// at is this browser's clock when the answer came.
type Volume = { range: Range; stats: VolumeStats; at: number };
type System = { range: Range; stats: SystemStats; at: number };

const endOf = (time: string, seconds: number) =>
  new Date(Date.parse(time) + seconds * 1000);

const clockOf = (d: Date) => `${pad(d.getHours())}:${pad(d.getMinutes())}`;

function Section({
  title,
  sub,
  controls,
  note,
  stale = false,
  children,
}: {
  title: string;
  sub: string;
  controls?: ReactNode;
  // Between the head and the panel.
  note?: ReactNode;
  // Whether the panel shows an earlier request's answer.
  stale?: boolean;
  children: ReactNode;
}) {
  return (
    <section aria-label={title}>
      <div className="sec-head">
        <div>
          <h2 className="sec-title">{title}</h2>
          <p className="sec-sub">{sub}</p>
        </div>
        {controls}
      </div>
      {note}
      <div
        className={stale ? "panel hist stale" : "panel hist"}
        aria-busy={stale}
      >
        {children}
      </div>
    </section>
  );
}

// Missing stands in for a chart without its data; the error stands once, above.
const Missing = ({ loading }: { loading: boolean }) => (
  <Empty>{loading ? "Loading…" : "Not loaded"}</Empty>
);

const Collected = ({ since }: { since: string | null }) => (
  <Empty>
    {since
      ? `Collected since ${formatDateTime(since)}`
      : "Nothing collected yet."}
  </Empty>
);

function Choice<T extends string>({
  name,
  label,
  options,
  value,
  onChange,
}: {
  // Above the buttons, and label for a screen reader.
  name: string;
  label: string;
  options: { value: T; label: string }[];
  value: T;
  onChange: (value: T) => void;
}) {
  return (
    <div className="field">
      <span className="field-l">{name}</span>
      <div className="seg-ctl" role="group" aria-label={label}>
        {options.map((o) => (
          <button
            key={o.value}
            type="button"
            className={o.value === value ? "on" : undefined}
            aria-pressed={o.value === value}
            onClick={() => {
              if (o.value !== value) onChange(o.value);
            }}
          >
            {o.label}
          </button>
        ))}
      </div>
    </div>
  );
}

function Versions({ system: { stats, at } }: { system: System }) {
  const [open, setOpen] = useState(false);
  const detail = useId();
  const { hub, logStore, agents } = stats;
  const common = commonVersion(
    agents.map((a) => a.version),
    hub.version,
  );
  const known = agents.filter((a) => a.version);
  const others = known.filter((a) => a.version !== common);
  const ver = (text: string) => <span className="ver">{text}</span>;
  return (
    <>
      <div className="vstrip">
        <span>
          Smaug hub <span className="ver is-main">{hub.version}</span>
        </span>
        <span>Uptime {ver(uptimeText(at - Date.parse(hub.startedAt)))}</span>
        <span>VictoriaLogs {logStore ? ver(logStore.version) : "unknown"}</span>
        <span>Schema {ver(`migration ${hub.migration}`)}</span>
        <span>
          {common ? (
            <>
              Agents {ver(`${known.length - others.length} of ${known.length}`)}{" "}
              on {ver(common)}
            </>
          ) : (
            "No agent reported yet"
          )}
          {others.map((a) => (
            <span key={a.host} className="tag tag-warn">
              {a.host} · {a.version}
            </span>
          ))}
        </span>
        <button
          type="button"
          className="act"
          aria-expanded={open}
          aria-controls={detail}
          onClick={() => setOpen(!open)}
        >
          {open ? "Hide details" : "Details"}
        </button>
      </div>
      <div className="vdetail" id={detail} hidden={!open}>
        {agents.length === 0 ? (
          <Empty>No hosts</Empty>
        ) : (
          <table className="t">
            <thead>
              <tr>
                <th>Host</th>
                <th>Agent</th>
                <th>Last seen</th>
              </tr>
            </thead>
            <tbody>
              {agents.map((a) => (
                <tr key={a.host}>
                  <Cell className="cell-head">
                    <span className="text-ink">{a.host}</span>
                  </Cell>
                  <Cell label="Agent">
                    {a.version ? (
                      <span
                        className={a.version === common ? "ver" : "ver warn-t"}
                      >
                        {a.version}
                      </span>
                    ) : (
                      "—"
                    )}
                  </Cell>
                  <Cell label="Last seen">
                    {a.lastSeen ? <RelTime at={a.lastSeen} /> : "never"}
                  </Cell>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </>
  );
}

// TodayTile compares with yesterday up to the same time. The answer's end is no
// clock: it is the running step's, up to 12 hours ahead.
function TodayTile({ volume, failed }: { volume?: Volume; failed: boolean }) {
  if (!volume)
    return <StatTile label="Lines today" value={failed ? null : undefined} />;
  const now = new Date(volume.at);
  const { today, yesterdaySameHour: before } = linesToday(
    volume.stats.hourly.buckets,
    now,
  );
  return (
    <StatTile label="Lines today" value={compact(today)}>
      <b>
        {before > 0 ? `${signedText((today / before - 1) * 100, 1)} %` : "—"}
      </b>{" "}
      vs. yesterday by {clockOf(now)}
    </StatTile>
  );
}

function Tiles({
  volume,
  volumeFailed,
  system,
  systemFailed,
}: {
  volume?: Volume;
  volumeFailed: boolean;
  system?: System;
  systemFailed: boolean;
}) {
  const today = <TodayTile volume={volume} failed={volumeFailed} />;
  if (!system) {
    const value = systemFailed ? null : undefined;
    return (
      <>
        <StatTile label="Lines stored" value={value} />
        {today}
        <StatTile label="Ingest rate now" value={value} />
        <StatTile label="Store size on disk" value={value} />
        <StatTile label="Patterns" value={value} />
        <StatTile label="Hosts reporting" value={value} />
      </>
    );
  }
  const { logStore, rate, patterns, hosts, samplesSince } = system.stats;
  // The hub reads the store every 10 minutes: older means it cannot, as do
  // counts that failed.
  const old =
    logStore &&
    (volumeFailed || system.at - Date.parse(logStore.at) > 30 * 60_000)
      ? `as of ${formatDateTime(logStore.at)}`
      : undefined;
  const [size, unit] = logStore ? bytesText(logStore.bytes).split(" ") : [];
  return (
    <>
      <StatTile
        label="Lines stored"
        value={logStore && compact(logStore.lines)}
        note={old}
      >
        {logStore &&
          logStore.retentionSeconds > 0 &&
          `${durationText(logStore.retentionSeconds * 1000)} retention`}
      </StatTile>
      {today}
      <StatTile
        label="Ingest rate now"
        value={samplesSince ? rateText(rate.linesPerSecond) : null}
        unit="lines/s"
      >
        {samplesSince ? (
          <span className="tile-trend">
            <TileSpark
              values={rate.recent}
              label="Lines per second, last 6 hours"
            />
            last 6 h
          </span>
        ) : (
          "nothing collected yet"
        )}
      </StatTile>
      <StatTile
        label="Store size on disk"
        value={logStore && size}
        unit={unit}
        note={old}
      >
        {logStore &&
          logStore.lines > 0 &&
          `${full(logStore.bytes / logStore.lines)} bytes per line`}
      </StatTile>
      <StatTile label="Patterns" value={compact(patterns.total)}>
        <b>{full(patterns.new24h)}</b> new in 24 h, {full(patterns.muted)} muted
      </StatTile>
      <StatTile
        label="Hosts reporting"
        value={`${hosts.reporting} of ${hosts.total}`}
      >
        {full(hosts.containers)}{" "}
        {hosts.containers === 1 ? "container" : "containers"}
      </StatTile>
    </>
  );
}

function ShareChart({ volume: { range, stats } }: { volume: Volume }) {
  const buckets = stats.buckets.slice(stats.leadSteps);
  const total = sum(buckets.map((b) => totalOf(b)));
  if (total === 0) return <Empty>No lines in this range</Empty>;
  const error = buckets.map((b) => shareOf(b, "error"));
  const warn = buckets.map((b) => shareOf(b, "warn"));
  const both = median(
    error.flatMap((e, i) => (e === null ? [] : [e + warn[i]!])),
  );
  const overall = (key: LevelKey) =>
    percentText((100 * sum(buckets.map((b) => b[key]))) / total);
  return (
    <LineChart
      head={
        <span>
          error <b>{overall("error")}</b>
          {sep}warn <b>{overall("warn")}</b> of all lines in {range.label}
        </span>
      }
      label={`Share of lines at error and at warn in ${range.label}: error ${overall("error")}, warn ${overall("warn")}, median of both together ${percentText(both)}`}
      series={[
        { name: "warn", tone: "warn", values: warn },
        { name: "error", tone: "bad", values: error },
      ]}
      reference={{
        name: `median ${both.toFixed(1)} %`,
        label: "median of both",
        value: both,
      }}
      start={Date.parse(buckets[0].time)}
      end={endOf(lastOf(buckets).time, stats.stepSeconds).getTime()}
      titleOf={(i) =>
        rangeText(
          new Date(buckets[i].time),
          endOf(buckets[i].time, stats.stepSeconds),
        )
      }
      tickText={(v) => `${v} %`}
      valueText={(v) => (v === null ? "no lines" : percentText(v))}
    />
  );
}

// The top of what the hub measures.
const delayLimit = "≥ 55 min";

function DelayChart({ system: { range, stats } }: { system: System }) {
  const { delay, delayTotal, samplesSince } = stats;
  if (delay.every((d) => d.p50Ms === null))
    return <Collected since={samplesSince} />;
  // One unit for the whole axis: long delays read better in minutes.
  const known = delay.flatMap((d) => (d.over ? [] : [d.p95Ms ?? 0]));
  const [size, unit] =
    Math.max(0, ...known) > 300_000 ? [60_000, "min"] : [1000, "s"];
  const p95 = delay.map((d) =>
    d.p95Ms === null ? null : d.over ? Infinity : d.p95Ms / size,
  );
  // Over the limit too when it reads the same as an over p95.
  const p50 = delay.map((d) =>
    d.p50Ms === null
      ? null
      : d.over && d.p50Ms === d.p95Ms
        ? Infinity
        : d.p50Ms / size,
  );
  const text = (ms: number | null, over: boolean) =>
    over ? delayLimit : ms === null ? "—" : durationText(ms);
  const middle = text(
    delayTotal.p50Ms,
    delayTotal.over && delayTotal.p50Ms === delayTotal.p95Ms,
  );
  const high = text(delayTotal.p95Ms, delayTotal.over);
  return (
    <LineChart
      head={
        <span>
          median <b>{middle}</b>
          {sep}p95 <b>{high}</b> in {range.label}
        </span>
      }
      label={`Ingest delay in ${range.label}: median ${middle}, 95th percentile ${high}`}
      series={[
        { name: "p95", tone: "muted", values: p95 },
        { name: "median", tone: "ink", values: p50 },
      ]}
      // Room for the limit's name on the axis.
      left={p95.includes(Infinity) ? 64 : undefined}
      start={Date.parse(delay[0].time)}
      end={endOf(lastOf(delay).time, range.stepSeconds).getTime()}
      titleOf={(i) =>
        rangeText(
          new Date(delay[i].time),
          endOf(delay[i].time, range.stepSeconds),
        )
      }
      tickText={(v) => `${v} ${unit}`}
      valueText={(v) =>
        v === null
          ? "no lines"
          : v === Infinity
            ? delayLimit
            : durationText(v * size)
      }
    />
  );
}

const levelLegend = (
  <span className="legend">
    {levels.map((l) => (
      <span key={l.key}>
        <i className={`sw sw-${l.key}`} />
        {l.label}
      </span>
    ))}
  </span>
);

// Rank is a list of who logged, linked to the lines where linkOf says so.
function Rank({
  rows,
  kind,
  linkOf,
  columnsOf,
}: {
  rows: ({ name: string } & LevelTotals)[];
  kind: string;
  linkOf: (name: string) => string;
  columnsOf?: (total: number) => RankColumn[];
}) {
  if (rows.length === 0) return <Empty>No lines in this range</Empty>;
  const total = sum(rows.map((r) => totalOf(r)));
  const count = `${rows.length} ${kind}${rows.length === 1 ? "" : "s"}`;
  const first = rows[0].name || `(no ${kind})`;
  return (
    <>
      <div className="hist-head">
        <span>
          <b>{count}</b>
          {sep}most lines first
        </span>
        {levelLegend}
      </div>
      <RankBars
        label={`Lines by ${kind}: ${count}, ${full(total)} lines, most from ${first} with ${full(totalOf(rows[0]))}`}
        rows={topWithOther(rows, topRows).map((r) => ({
          ...r,
          name: r.name || `(no ${kind})`,
          to: r.other || !r.name ? undefined : linkOf(r.name),
        }))}
        total={total}
        columns={columnsOf?.(total)}
      />
    </>
  );
}

const logsUrl = (filters: Record<string, string>) =>
  `/?${new URLSearchParams(filters)}`;

// The Logs page goes back 7 days at most.
const logsRange = (range: Range) => (range.value === "24h" ? "24h" : "7d");

function StoragePanel({ stats }: { stats: SystemStats }) {
  const { storage, logStore, samplesSince } = stats;
  if (storage.length < 2) return <Collected since={samplesSince} />;
  const [first, last] = [storage[0], lastOf(storage)];
  const used = bytesText(logStore?.bytes ?? last.bytes);
  const days = (Date.parse(last.time) - Date.parse(first.time)) / dayMs;
  // Two points around midnight say nothing about a day.
  const growth = days >= minGrowthDays ? (last.bytes - first.bytes) / days : 0;
  return (
    <AreaChart
      head={
        <>
          <span>
            <b>{used}</b> used
          </span>
          {growth > 0 && (
            <span>
              ≈ <b>{bytesText(growth)}</b> more per day
            </span>
          )}
        </>
      }
      label={`Disk used by the log store: ${used} now, ${bytesText(first.bytes)} on ${formatDateTime(first.time)}`}
      name="used"
      points={storage}
      limit={logStore?.maxBytes ?? 0}
    />
  );
}

function PatternsPanel({ stats: { patterns } }: { stats: SystemStats }) {
  // 30 times 24 hours touch 31 days: the oldest is cut, so left out.
  const days = foldLocalDays(
    patterns.newHourly.start,
    patterns.newHourly.counts,
  ).slice(-30);
  const added = full(sum(days.map((d) => d.count)));
  return (
    <>
      <div className="hist-head">
        <span>
          <b>{full(patterns.total)}</b> patterns
        </span>
        <span>
          <b>{full(patterns.withLevel)}</b> with a level{sep}
          <b>{full(patterns.muted)}</b> muted
        </span>
      </div>
      {days.length > 0 && (
        <ColumnChart
          label={`New patterns per day over 30 days: ${added} in all, ${full(patterns.total)} patterns known`}
          name="new patterns"
          days={days}
        />
      )}
    </>
  );
}

function Figure({
  name,
  hint,
  value,
}: {
  name: string;
  hint?: string;
  value: number;
}) {
  return (
    <div>
      <dt>
        {name}
        {hint && <small>{hint}</small>}
      </dt>
      <dd>{full(value)}</dd>
    </div>
  );
}

function LineFormat({ ecs, raw }: { ecs: number; raw: number }) {
  const total = ecs + raw;
  if (total === 0) return null;
  const parts = [
    { key: "ecs", label: "ECS", lines: ecs },
    { key: "raw", label: "raw", lines: raw },
  ].map((p) => ({ ...p, percent: wholePercent(p.lines, total) }));
  return (
    <div className="is-split">
      <dt>Line format</dt>
      <dd>
        <div
          className="split"
          role="img"
          aria-label={parts.map((p) => `${p.percent} ${p.label}`).join(", ")}
        >
          {parts.map(
            (p) =>
              p.lines > 0 && (
                <span
                  key={p.key}
                  className={`sw-${p.key}`}
                  style={{ flex: p.lines / total }}
                />
              ),
          )}
        </div>
        <div className="split-legend legend">
          {parts.map((p) => (
            <span key={p.key}>
              <i className={`sw sw-${p.key}`} />
              {p.label} <b>{p.percent}</b>
            </span>
          ))}
        </div>
      </dd>
    </div>
  );
}

function PipelinePanel({ stats }: { stats: SystemStats }) {
  const { pipeline: p, samplesSince } = stats;
  if (!samplesSince) return <Collected since={null} />;
  return (
    <dl className="figs">
      <Figure name="Batches accepted" value={p.batchesAccepted} />
      <Figure
        name="Duplicate lines dropped"
        hint="not above the hub's cursor"
        value={p.duplicates}
      />
      <Figure
        name="Batches refused"
        hint="answered 400 or 413"
        value={p.batchesRefused}
      />
      <Figure
        name="Lines with masked secrets"
        hint="about; counted by agents from this version on"
        value={p.masked}
      />
      <LineFormat ecs={p.ecs} raw={p.raw} />
      <Figure name="Notifications sent" value={p.notifySent} />
      <Figure
        name="Notifications failed"
        hint="tried again later"
        value={p.notifyFailed}
      />
    </dl>
  );
}

const lineOptions: { value: MovingLine; label: string }[] = [
  { value: "average", label: "Average" },
  { value: "median", label: "Median" },
];

export function StatisticsPage() {
  usePageTitle("Statistics");
  const params = useQuery();
  const range =
    ranges.find((r) => r.value === params.get("range")) ?? defaultRange;
  const [tick, setTick] = useState(0);
  const [hidden, setHidden] = useState<LevelKey[]>([]);
  const [line, setLine] = useState<MovingLine>("average");
  const volume = useLoad(
    useCallback(async (): Promise<Volume> => {
      const stats = await getVolumeStats(range.value);
      return { range, stats, at: Date.now() };
    }, [range]),
    tick,
  );
  const system = useLoad(
    useCallback(async (): Promise<System> => {
      const stats = await getSystemStats(range.value);
      return { range, stats, at: Date.now() };
    }, [range]),
    tick,
  );
  const toggle = (key: LevelKey) =>
    setHidden(
      hidden.includes(key) ? hidden.filter((k) => k !== key) : [...hidden, key],
    );

  const v = volume.data;
  const s = system.data;
  const hours = v && foldWeekHour(v.stats.hourly.buckets, v.at);
  // Names what is on screen, else what is asked for.
  const shown = v?.range ?? range;
  const { stepSeconds, leadSteps } = v?.stats ?? range;
  const step = spanText(stepSeconds);
  const lineName = `${spanText(leadSteps * stepSeconds)} ${line}`;
  const seconds =
    v && (Date.parse(v.stats.end) - Date.parse(v.stats.start)) / 1000;
  const rankSub =
    shown.value === "30d"
      ? "A row opens its lines of the last 7 d in Logs."
      : "A row opens its lines in Logs.";

  return (
    <>
      <h1 className="sr-only">Statistics</h1>
      {system.error && (
        <ErrorNote
          error={system.error}
          onRetry={system.retry}
          stale={!!s}
          label="Could not load the hub's figures"
        />
      )}
      {(s || system.loading) && (
        <section className="panel" aria-label="Versions">
          {s ? <Versions system={s} /> : <div className="vstrip">Loading…</div>}
        </section>
      )}
      <section className="panel tiles" aria-label="Key figures">
        <Tiles
          volume={v}
          volumeFailed={!!volume.error}
          system={s}
          systemFailed={!!system.error}
        />
      </section>

      <Section
        title="Lines over time"
        sub={`Lines per ${step}, stacked by level. The line is their ${lineName}, dashed the median of all columns.`}
        controls={
          <div className="ctl-row">
            <Choice
              name="Time range"
              label="Time range"
              options={ranges}
              value={range.value}
              onChange={(value) => {
                const next = new URLSearchParams(params);
                next.set("range", value === defaultRange.value ? "" : value);
                setQuery(next);
              }}
            />
            <div className="field">
              <span className="field-l">Levels</span>
              <div className="lchips" role="group" aria-label="Levels shown">
                {levels.map(({ key, label }) => (
                  <button
                    key={key}
                    type="button"
                    className="lchip"
                    aria-pressed={!hidden.includes(key)}
                    onClick={() => toggle(key)}
                  >
                    <i className={`sw sw-${key}`} />
                    {label}
                  </button>
                ))}
              </div>
            </div>
            <Choice
              name="Line"
              label="Line over the columns"
              options={lineOptions}
              value={line}
              onChange={setLine}
            />
            <button
              type="button"
              className="btn"
              disabled={volume.loading || system.loading}
              onClick={() => setTick((t) => t + 1)}
            >
              Reload
            </button>
          </div>
        }
        note={
          volume.error && (
            <ErrorNote
              error={volume.error}
              onRetry={volume.retry}
              stale={!!v}
              label="Could not count the lines"
            />
          )
        }
        stale={!!v && volume.stale}
      >
        {v ? (
          <VolumeChart
            buckets={v.stats.buckets}
            lead={v.stats.leadSteps}
            stepSeconds={v.stats.stepSeconds}
            now={v.at}
            hidden={hidden}
            line={line}
          />
        ) : (
          <Missing loading={volume.loading} />
        )}
      </Section>

      <div className="cols-2">
        <Section
          title="Error and warning share"
          sub={`Lines at error and at warn, in percent of all lines per ${step}. Dashed: the median of both together.`}
          stale={!!v && volume.stale}
        >
          {v ? <ShareChart volume={v} /> : <Missing loading={volume.loading} />}
        </Section>
        <Section
          title="Ingest delay"
          sub={`From a line's timestamp until it is stored, per ${spanText((s?.range ?? range).stepSeconds)}.`}
          stale={!!s && system.stale}
        >
          {s ? <DelayChart system={s} /> : <Missing loading={system.loading} />}
        </Section>
      </div>

      <Section
        title="When logs arrive"
        sub={`Lines per hour by weekday and hour of day, averaged over the last ${shown.days}.`}
        stale={!!v && volume.stale}
      >
        {!v ? (
          <Missing loading={volume.loading} />
        ) : hours?.some((day) => day.some((lines) => lines !== null)) ? (
          <Heatmap cells={hours} />
        ) : v.stats.hourly.buckets.some((b) => totalOf(b) > 0) ? (
          <Empty>No whole hour yet</Empty>
        ) : (
          <Empty>No lines in the last {shown.days}</Empty>
        )}
      </Section>

      <div className="cols-2">
        <Section
          title="Volume by app"
          sub={`Lines in the last ${shown.label}, each bar split by level. ${rankSub}`}
          stale={!!v && volume.stale}
        >
          {v ? (
            <Rank
              rows={v.stats.apps.map((a) => ({ ...a, name: a.app }))}
              kind="app"
              linkOf={(ownapp) => logsUrl({ ownapp, range: logsRange(shown) })}
            />
          ) : (
            <Missing loading={volume.loading} />
          )}
        </Section>
        <Section
          title="Volume by host"
          sub={`Lines in the last ${shown.label}, with their mean rate and share. ${rankSub}`}
          stale={!!v && volume.stale}
        >
          {v ? (
            <Rank
              rows={v.stats.hosts.map((h) => ({ ...h, name: h.host }))}
              kind="host"
              linkOf={(host) => logsUrl({ host, range: logsRange(shown) })}
              columnsOf={(total) => [
                {
                  name: "lines/s",
                  short: "/s",
                  text: (r) => rateText(totalOf(r) / seconds!),
                },
                {
                  name: "share",
                  short: "%",
                  text: (r) => wholePercent(totalOf(r), total),
                },
              ]}
            />
          ) : (
            <Missing loading={volume.loading} />
          )}
        </Section>
      </div>

      <div className="cols-3">
        <Section
          title="Storage"
          sub="Disk used by the log store, a point per day over 30 days."
        >
          {s ? (
            <StoragePanel stats={s.stats} />
          ) : (
            <Missing loading={system.loading} />
          )}
        </Section>
        <Section
          title="Patterns"
          sub="New patterns per day over 30 days, by their first line."
        >
          {s ? (
            <PatternsPanel stats={s.stats} />
          ) : (
            <Missing loading={system.loading} />
          )}
        </Section>
        <Section
          title="Pipeline"
          sub="What the agents delivered and what the hub did with it, last 24 h."
        >
          {s ? (
            <PipelinePanel stats={s.stats} />
          ) : (
            <Missing loading={system.loading} />
          )}
        </Section>
      </div>
    </>
  );
}
