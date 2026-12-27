// VolumeChart: lines over time, stacked by level, under a moving line.
import { useId, useState } from "react";

import type { HistogramBucket } from "../../api/client";
import { sep } from "../../router";
import {
  compact,
  firstFilled,
  full,
  lastOf,
  levels,
  median,
  movingAverage,
  movingMedian,
  spanText,
  sum,
  totalOf,
  type LevelKey,
} from "../../stats";
import { dayOf, pad, rangeText } from "../Histogram";
import {
  Ends,
  endsWidth,
  EndsLegend,
  Frame,
  Hatch,
  LineKey,
  Tip,
  TipRow,
  XAxis,
  YAxis,
} from "./parts";
import {
  columnWidth,
  indexIn,
  px,
  timeTicks,
  topRound,
  useWidth,
  yTicks,
} from "./scale";

const left = 44;
const top = 20;
const plotHeight = 280;
const base = top + plotHeight;
const height = base + 22;

const weekdays = "Sun Mon Tue Wed Thu Fri Sat".split(" ");

export type MovingLine = "average" | "median";

export function VolumeChart({
  buckets,
  lead,
  stepSeconds,
  now,
  hidden,
  line,
}: {
  // lead columns that only feed the moving line, then those drawn.
  buckets: HistogramBucket[];
  // The moving window too.
  lead: number;
  stepSeconds: number;
  // When the buckets were counted, in the browser's milliseconds: the last
  // column may still be running then.
  now: number;
  hidden: readonly LevelKey[];
  line: MovingLine;
}) {
  const [ref, width] = useWidth();
  const [active, setActive] = useState<number>();
  const id = useId();

  const shown = levels.filter((l) => !hidden.includes(l.key));
  const all = buckets.map((b) =>
    totalOf(
      b,
      shown.map((l) => l.key),
    ),
  );
  const drawn = buckets.slice(lead);
  const totals = all.slice(lead);
  // Only whole columns since the first line make the moving line, the median
  // and the peak: from first up to done.
  const running =
    Date.parse(lastOf(buckets).time) + stepSeconds * 1000 > now
      ? drawn.length - 1
      : -1;
  const first = firstFilled(buckets);
  const done = running >= 0 ? all.length - 1 : all.length;
  const known = (line === "average" ? movingAverage : movingMedian)(
    all.slice(first, done),
    lead,
  );
  // The moving line at a drawn column, undefined where there is none.
  const movingAt = (i: number): number | undefined => known[i + lead - first];
  const moving = known.slice(Math.max(0, lead - first));
  const settled = all.slice(Math.max(first, lead), done);
  const hasLine = settled.length > 0;
  // The last column with a value of the moving line.
  const lineEnd = done - 1 - lead;
  const middle = median(settled);
  const total = sum(totals);
  const peak = Math.max(0, ...settled);
  const peakAt = totals.indexOf(peak);
  const step = spanText(stepSeconds);
  const lineName = `${spanText(lead * stepSeconds)} ${line}`;
  const middleName = `median ${compact(middle)}`;
  const startOf = (i: number) => new Date(drawn[i].time);
  const endOf = (i: number) =>
    new Date(startOf(i).getTime() + stepSeconds * 1000);

  // A weekday names one day of a week only.
  const peakWhen = () => {
    const d = startOf(peakAt);
    const weekly = drawn.length * stepSeconds <= 7 * 86_400;
    return `${weekly ? weekdays[d.getDay()] : dayOf(d)} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
  };
  const wide = width >= 640;
  const head = (
    <div className="hist-head">
      <span>
        <b>{compact(total)} lines</b>
        {sep}
        {step} per column
        {peak > 0 && (
          <>
            {sep}peak <b>{compact(peak)}</b> {peakWhen()}
          </>
        )}
      </span>
      {!wide && total > 0 && hasLine && (
        <EndsLegend
          ends={[
            { tone: "ink", text: lineName },
            { tone: "ref", text: middleName },
          ]}
        />
      )}
    </div>
  );
  if (total === 0)
    return (
      <>
        {head}
        <div ref={ref} className="chart chart-empty" style={{ height }}>
          {shown.length === 0 ? "No level shown" : "No lines in this range"}
        </div>
      </>
    );

  const count = drawn.length;
  const right = wide ? endsWidth([lineName, middleName]) : 2;
  const plot = Math.max(40, width - left - right);
  const band = plot / count;
  const column = columnWidth(band);
  const gap = column >= 4 ? 2 : 1;
  const ticks = yTicks(Math.max(...totals, ...moving), true);
  const xOf = (i: number) => left + (i + 0.5) * band;
  const yOf = (v: number) => base - (v / lastOf(ticks)) * plotHeight;
  const lineStart = lineEnd + 1 - moving.length;
  const points = moving
    .map((v, i) => `${px(xOf(lineStart + i))},${px(yOf(v))}`)
    .join(" ");
  const middleY = px(yOf(middle));
  const at = active !== undefined && active < count ? active : undefined;
  const dot = (i: number, value: number | undefined) =>
    value !== undefined && (
      <circle
        className="c-dot f-ink"
        cx={px(xOf(i))}
        cy={px(yOf(value))}
        r="4"
      />
    );
  const orNone = (value: number | undefined) =>
    value === undefined ? "—" : full(value);
  const summary = hasLine
    ? `at most ${full(peak)}, ${rangeText(startOf(peakAt), endOf(peakAt), " to ")}, median ${full(middle)}; ${lineName} at the end ${full(lastOf(moving))}`
    : "no whole column yet";

  const segments = (b: HistogramBucket, i: number) => {
    let below = 0;
    return shown
      .filter((l) => b[l.key] > 0)
      .map(({ key }, k) => {
        const from = yOf(below);
        below += b[key];
        const y = yOf(below);
        return (
          <rect
            key={key}
            className={`seg-${key}`}
            fill={key === "none" ? `url(#${id}hatch)` : undefined}
            x={px(xOf(i) - column / 2)}
            y={px(y)}
            width={px(column)}
            // One error among thousands of lines still shows.
            height={px(Math.max(1, from - y - (k > 0 ? gap : 0)))}
          />
        );
      });
  };

  return (
    <>
      {head}
      <Frame
        boxRef={ref}
        width={width}
        height={height}
        label={`Lines over time, stacked by level: ${full(total)} lines, ${step} per column, ${summary}`}
        onPoint={(p) => setActive(p && indexIn(p.x, left, plot, count))}
        above={
          at !== undefined && (
            <Tip
              title={rangeText(startOf(at), endOf(at))}
              from={left + at * band}
              to={left + (at + 1) * band}
            >
              <TipRow
                label={at === running ? "lines so far" : "lines"}
                value={full(totals[at])}
              />
              {shown.map(({ key, label }) => (
                <TipRow
                  key={key}
                  mark={<i className={`sw sw-${key}`} />}
                  label={label}
                  value={full(drawn[at][key])}
                  zero={drawn[at][key] === 0}
                />
              ))}
              <div className="tip-sep">
                <TipRow
                  mark={<LineKey tone="ink" />}
                  label={lineName}
                  value={orNone(movingAt(at))}
                />
                <TipRow
                  mark={<LineKey tone="ref" />}
                  label="median of all"
                  value={orNone(hasLine ? middle : undefined)}
                />
              </div>
            </Tip>
          )
        }
      >
        <defs>
          <Hatch id={`${id}hatch`} />
          {totals.map((n, i) => (
            <clipPath key={i} id={`${id}${i}`}>
              <path
                d={topRound(xOf(i) - column / 2, yOf(n), column, base - yOf(n))}
              />
            </clipPath>
          ))}
        </defs>
        <YAxis
          ticks={ticks}
          yOf={yOf}
          left={left}
          right={left + plot}
          text={compact}
        />
        {at !== undefined && (
          <rect
            className="c-hl"
            x={px(left + at * band)}
            y={top}
            width={px(band)}
            height={plotHeight}
          />
        )}
        {drawn.map((b, i) => (
          <g key={b.time} clipPath={`url(#${id}${i})`}>
            {segments(b, i)}
          </g>
        ))}
        <XAxis
          ticks={timeTicks(
            startOf(0).getTime(),
            endOf(count - 1).getTime(),
            plot,
          )}
          left={left}
          plot={plot}
          base={base}
          width={width}
        />
        {hasLine && (
          <>
            <line
              className="c-ref"
              x1={left}
              x2={left + plot}
              y1={middleY}
              y2={middleY}
            />
            <polyline className="c-halo" points={points} />
            <polyline className="c-ln s-ink" points={points} />
            {dot(lineEnd, lastOf(moving))}
          </>
        )}
        {peak > 0 && (
          <text
            className="c-tick is-peak"
            x={px(Math.max(left + 16, Math.min(left + plot - 16, xOf(peakAt))))}
            y={px(yOf(peak) - 6)}
            textAnchor="middle"
          >
            {compact(peak)}
          </text>
        )}
        {wide && hasLine && (
          <Ends
            ends={[
              { y: yOf(lastOf(moving)), tone: "ink", text: lineName },
              { y: yOf(middle), tone: "ref", text: middleName },
            ]}
            x={left + plot}
            top={top}
            base={base}
          />
        )}
        {at !== undefined && dot(at, movingAt(at))}
      </Frame>
    </>
  );
}
