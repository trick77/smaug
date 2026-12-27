// ColumnChart: a count per day in one quiet colour.
import { useState } from "react";

import { compact, full, lastOf } from "../../stats";
import { dayOf } from "../Histogram";
import { Frame, Tip, TipRow, XAxis, YAxis } from "./parts";
import {
  columnWidth,
  indexIn,
  px,
  timeTicks,
  topRound,
  useWidth,
  yTicks,
} from "./scale";

const left = 34;
const top = 12;
const plotHeight = 150;
const base = top + plotHeight;

export function ColumnChart({
  label,
  name,
  days,
}: {
  label: string;
  // What is counted, in the tooltip.
  name: string;
  // Every day, oldest first.
  days: { day: Date; count: number }[];
}) {
  const [ref, width] = useWidth();
  const [active, setActive] = useState<number>();
  const count = days.length;
  const at = active !== undefined && active < count ? active : undefined;
  const plot = Math.max(40, width - left - 2);
  const band = plot / count;
  const column = columnWidth(band);
  const ticks = yTicks(Math.max(0, ...days.map((d) => d.count)), true);
  const yOf = (v: number) => base - (v / lastOf(ticks)) * plotHeight;
  const last = days[count - 1].day;
  return (
    <Frame
      boxRef={ref}
      width={width}
      height={base + 22}
      label={label}
      onPoint={(p) => setActive(p && indexIn(p.x, left, plot, count))}
      above={
        at !== undefined && (
          <Tip
            title={dayOf(days[at].day)}
            from={left + at * band}
            to={left + (at + 1) * band}
          >
            <TipRow
              label={name}
              value={full(days[at].count)}
              zero={days[at].count === 0}
            />
          </Tip>
        )
      }
    >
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
      {days.map(
        (d, i) =>
          d.count > 0 && (
            <path
              key={d.day.getTime()}
              className="c-col"
              d={topRound(
                left + i * band + (band - column) / 2,
                yOf(d.count),
                column,
                base - yOf(d.count),
              )}
            />
          ),
      )}
      <XAxis
        ticks={timeTicks(
          days[0].day.getTime(),
          new Date(
            last.getFullYear(),
            last.getMonth(),
            last.getDate() + 1,
          ).getTime(),
          plot,
        )}
        left={left}
        plot={plot}
        base={base}
        width={width}
      />
    </Frame>
  );
}
