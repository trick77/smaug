// LineChart: a few series over the same times, each named at its right end.
import { useState, type ReactNode } from "react";

import { lastOf } from "../../stats";
import {
  Ends,
  endsWidth,
  EndsLegend,
  Frame,
  LineKey,
  Tip,
  TipRow,
  XAxis,
  YAxis,
  type Tone,
} from "./parts";
import { px, timeTicks, useWidth, yTicks } from "./scale";

const top = 12;
const plotHeight = 150;
const base = top + plotHeight;
// Between the scale's highest tick and the top edge, where points beyond it
// stand.
const beyondHeight = 22;

export type Series = {
  // At its line's right end; label names it in the legend and the tooltip
  // where that is a figure.
  name: string;
  label?: string;
  tone: Tone;
  // null is a gap, Infinity a point beyond the scale: a dot alone at the top
  // edge, which gets valueText's name for it.
  values: (number | null)[];
};

export type Reference = { name: string; label?: string; value: number };

// runs splits a line at its gaps.
export function runs(values: (number | null)[]): number[][] {
  const out: number[][] = [];
  values.forEach((v, i) => {
    if (v === null) return;
    if (i > 0 && values[i - 1] !== null) lastOf(out).push(i);
    else out.push([i]);
  });
  return out;
}

const onScale = (values: (number | null)[]) =>
  values.map((v) => (v === Infinity ? null : v));

// lastPlace is where a line ends, -1 without a value.
const lastPlace = (values: (number | null)[]) =>
  values.reduce<number>((last, v, i) => (v === null ? last : i), -1);

export function LineChart({
  head,
  label,
  series,
  reference,
  start,
  end,
  places,
  titleOf,
  tickText,
  valueText,
  left = 46,
  area = false,
  children,
}: {
  // The line above the chart.
  head: ReactNode;
  label: string;
  series: Series[];
  // A dashed line across.
  reference?: Reference;
  // The time axis, as the browser's milliseconds.
  start: number;
  end: number;
  // Where the values stand, as parts of the width; evenly without.
  places?: number[];
  // A place's time in the tooltip.
  titleOf: (i: number) => string;
  tickText: (value: number) => string;
  valueText: (value: number | null) => string;
  left?: number;
  // Fill below the first series.
  area?: boolean;
  // More rows in the tooltip.
  children?: (i: number) => ReactNode;
}) {
  const [ref, width] = useWidth();
  const [active, setActive] = useState<number>();
  const count = series[0].values.length;
  const at = active !== undefined && active < count ? active : undefined;

  const names = [
    ...series.map((s) => ({ tone: s.tone, text: s.name })),
    ...(reference ? [{ tone: "ref" as const, text: reference.name }] : []),
  ];
  const wide = width >= 420;
  const right = wide ? endsWidth(names.map((n) => n.text)) : 6;
  const plot = Math.max(40, width - left - right);
  const finite = series
    .flatMap((s) => onScale(s.values))
    .filter((v) => v !== null);
  const beyond = series.some((s) => s.values.includes(Infinity));
  const scaleHeight = plotHeight - (beyond ? beyondHeight : 0);
  const ticks = yTicks(Math.max(0, ...finite, reference?.value ?? 0));
  const most = lastOf(ticks);
  const xOf = (i: number) => left + (places?.[i] ?? (i + 0.5) / count) * plot;
  const yOf = (v: number) =>
    v === Infinity ? top : base - (v / most) * scaleHeight;
  const point = (values: (number | null)[], i: number) =>
    `${px(xOf(i))},${px(yOf(values[i]!))}`;

  const nearest = (x: number) => {
    if (x < left - 8 || x > left + plot + 8) return undefined;
    let best = 0;
    for (let i = 1; i < count; i++)
      if (Math.abs(xOf(i) - x) < Math.abs(xOf(best) - x)) best = i;
    return best;
  };
  const dot = (s: Series, i: number) => (
    <circle
      key={`${s.name} ${i}`}
      className={`c-dot f-${s.tone}`}
      cx={px(xOf(i))}
      cy={px(yOf(s.values[i]!))}
      r="4"
    />
  );

  return (
    <>
      <div className="hist-head">
        {head}
        {!wide && names.length > 1 && (
          <EndsLegend
            ends={names.map((n, i) => ({
              ...n,
              text: series[i]?.label ?? n.text,
            }))}
          />
        )}
      </div>
      <Frame
        boxRef={ref}
        width={width}
        height={base + 22}
        label={label}
        onPoint={(p) => setActive(p && nearest(p.x))}
        above={
          at !== undefined && (
            <Tip title={titleOf(at)} from={xOf(at)} to={xOf(at)}>
              {series.map((s) => (
                <TipRow
                  key={s.name}
                  mark={<LineKey tone={s.tone} />}
                  label={s.label ?? s.name}
                  value={valueText(s.values[at])}
                  zero={s.values[at] === null}
                />
              ))}
              {children?.(at)}
              {reference && (
                <div className="tip-sep">
                  <TipRow
                    mark={<LineKey tone="ref" />}
                    label={reference.label ?? reference.name}
                    value={valueText(reference.value)}
                  />
                </div>
              )}
            </Tip>
          )
        }
      >
        <YAxis
          ticks={ticks}
          yOf={yOf}
          left={left}
          right={left + plot}
          text={tickText}
        />
        {beyond && (
          <g>
            <line
              className="c-grid"
              x1={left}
              x2={left + plot}
              y1={top + 0.5}
              y2={top + 0.5}
            />
            <text
              className="c-tick is-peak"
              x={left - 8}
              y={top + 4}
              textAnchor="end"
            >
              {valueText(Infinity)}
            </text>
          </g>
        )}
        {area &&
          runs(series[0].values).map((run) => (
            <path
              key={run[0]}
              className="c-area"
              d={`M${run.map((i) => point(series[0].values, i)).join("L")}L${px(xOf(lastOf(run)))},${base}L${px(xOf(run[0]))},${base}Z`}
            />
          ))}
        <XAxis
          ticks={timeTicks(start, end, plot)}
          left={left}
          plot={plot}
          base={base}
          width={width}
        />
        {reference && (
          <line
            className="c-ref"
            x1={left}
            x2={left + plot}
            y1={px(yOf(reference.value))}
            y2={px(yOf(reference.value))}
          />
        )}
        {at !== undefined && (
          <line
            className="c-cross"
            x1={px(xOf(at))}
            x2={px(xOf(at))}
            y1={top}
            y2={base}
          />
        )}
        {series.map((s) =>
          runs(onScale(s.values)).map((run) => (
            <path
              key={`${s.name} ${run[0]}`}
              className={`c-ln s-${s.tone}`}
              // A point alone: a line of no length still draws its round caps.
              d={`M${[run[0], ...run.slice(run.length > 1 ? 1 : 0)]
                .map((i) => point(s.values, i))
                .join("L")}`}
            />
          )),
        )}
        {series.map((s) => {
          const last = lastPlace(s.values);
          return s.values.map(
            (v, i) => (i === last || v === Infinity) && dot(s, i),
          );
        })}
        {at !== undefined &&
          series.map((s) => s.values[at] !== null && dot(s, at))}
        {wide && (
          <Ends
            ends={names.map((n, i) => {
              const s = series[i];
              const value = s
                ? (s.values[lastPlace(s.values)] ?? 0)
                : reference!.value;
              return { ...n, y: yOf(value) };
            })}
            x={left + plot}
            top={top}
            base={base}
          />
        )}
      </Frame>
    </>
  );
}
