// KeyFigures: how much is logged and stored, one tile each. The log store's
// count and the hub's own figures load and fail apart.

import {
  getLogHistogram,
  getSystemStats,
  type HistogramBucket,
  type SystemStats,
} from "../api/client";
import { useLoad } from "../load";
import {
  bytesText,
  compact,
  durationText,
  foldHours,
  full,
  hoursToday,
  linesToday,
  rateText,
  signedText,
} from "../stats";
import { StatTile, TileSpark } from "./charts/StatTile";
import { ErrorNote } from "./ErrorNote";
import { pad } from "./Histogram";
import { formatDateTime } from "./RelTime";

// at is this browser's clock when the answer came.
type Today = { hourly: HistogramBucket[]; at: number };
type System = { stats: SystemStats; at: number };

// The hub reads the store every 10 minutes: older means it cannot.
const oldAfter = 30 * 60_000;

async function loadToday(): Promise<Today> {
  const now = new Date();
  const start = new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1);
  const { buckets } = await getLogHistogram({
    start: start.toISOString(),
    end: now.toISOString(),
    q: "",
    app: "",
    host: "",
    container: "",
    stream: "",
    level: "",
    fields: [],
    muted: false,
  });
  return { hourly: foldHours(buckets, start), at: now.getTime() };
}

async function loadSystem(): Promise<System> {
  // The range only sets the delay's steps, which no tile shows.
  const stats = await getSystemStats("24h");
  return { stats, at: Date.now() };
}

function TodayTile({ today, failed }: { today?: Today; failed: boolean }) {
  if (!today)
    return <StatTile label="Lines today" value={failed ? null : undefined} />;
  const now = new Date(today.at);
  const { today: lines, yesterdaySameHour: before } = linesToday(
    today.hourly,
    now,
  );
  return (
    <StatTile
      label="Lines today"
      value={compact(lines)}
      spark={
        <TileSpark
          values={hoursToday(today.hourly, now)}
          label="Lines per hour today"
        />
      }
    >
      <b>
        {before > 0 ? `${signedText((lines / before - 1) * 100, 1)} %` : "—"}
      </b>{" "}
      vs. yesterday by {pad(now.getHours())}:{pad(now.getMinutes())}
    </StatTile>
  );
}

// trigger loads all of them again when it changes.
export const useKeyFigures = (trigger: unknown) => ({
  today: useLoad(loadToday, trigger, "today"),
  system: useLoad(loadSystem, trigger, "system"),
});

export function KeyFigures({
  figures: { today, system },
}: {
  figures: ReturnType<typeof useKeyFigures>;
}) {
  return (
    <>
      <StaleNote load={today} />
      <StaleNote load={system} />
      <Tiles today={today} system={system} />
    </>
  );
}

type Load<T> = ReturnType<typeof useLoad<T>>;

// StaleNote says that the tiles still show an earlier answer. Without one they
// show a dash instead.
function StaleNote({ load }: { load: Load<unknown> }) {
  if (!load.error || !load.data) return null;
  return (
    <ErrorNote
      error={load.error}
      onRetry={load.retry}
      onHide={load.hide}
      stale
      recovered={load.recovered}
      label="Could not load the key figures"
    />
  );
}

// The tiles stay one row: a narrow screen shows fewer, index.css has as many
// columns.
function Tiles({
  today,
  system,
}: {
  today: Load<Today>;
  system: Load<System>;
}) {
  const todayTile = <TodayTile today={today.data} failed={!!today.error} />;
  if (!system.data) {
    const value = system.error ? null : undefined;
    return (
      <section className="tiles" aria-label="Key figures">
        <StatTile label="Hosts reporting" value={value} />
        {todayTile}
        <StatTile label="Ingest rate now" from="tablet" value={value} />
        <StatTile label="Agent requests" from="desktop" value={value} />
        <StatTile label="Lines stored" from="desktop" value={value} />
        <StatTile label="Store size on disk" from="tablet" value={value} />
      </section>
    );
  }
  const { stats, at } = system.data;
  const { logStore, rate, requests, hosts, samplesSince, storage } = stats;
  // In the place of what stands there else: a line more would move the page.
  const old =
    logStore && at - Date.parse(logStore.at) > oldAfter
      ? `as of ${formatDateTime(logStore.at)}`
      : undefined;
  const [size, unit] = logStore ? bytesText(logStore.bytes).split(" ") : [];
  return (
    <section className="tiles" aria-label="Key figures">
      <StatTile
        label="Hosts reporting"
        value={`${hosts.reporting} of ${hosts.total}`}
      >
        {full(hosts.containers)}{" "}
        {hosts.containers === 1 ? "container" : "containers"}
      </StatTile>
      {todayTile}
      <StatTile
        label="Ingest rate now"
        from="tablet"
        value={samplesSince ? rateText(rate.linesPerSecond) : null}
        unit="lines/s"
        spark={
          samplesSince && (
            <TileSpark
              values={rate.recent}
              label="Lines per second, last 6 hours"
            />
          )
        }
      >
        {samplesSince ? "last 6 h" : "nothing collected yet"}
      </StatTile>
      <StatTile
        label="Agent requests"
        from="desktop"
        value={samplesSince ? rateText(requests.perMinute) : null}
        unit="/min"
        spark={
          samplesSince && (
            <TileSpark
              values={requests.recent}
              label="Agent requests per minute, last 6 hours"
            />
          )
        }
      >
        {samplesSince ? "last 6 h" : "nothing collected yet"}
      </StatTile>
      <StatTile
        label="Lines stored"
        from="desktop"
        value={logStore && compact(logStore.lines)}
      >
        {old ??
          (logStore &&
            logStore.retentionSeconds > 0 &&
            `${durationText(logStore.retentionSeconds * 1000)} retention`)}
      </StatTile>
      <StatTile
        label="Store size on disk"
        from="tablet"
        value={logStore && size}
        unit={unit}
        spark={
          <TileSpark
            values={storage.map((s) => s.bytes)}
            label="Store size per day, last 30 days"
          />
        }
      >
        {old ??
          (logStore &&
            logStore.lines > 0 &&
            `${full(logStore.bytes / logStore.lines)} bytes per line`)}
      </StatTile>
    </section>
  );
}
