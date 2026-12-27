// AreaChart: a size in bytes over days, with its limit where one is near.
import type { ReactNode } from "react";

import { byteUnits, bytesText, lastOf } from "../../stats";
import { dayOf } from "../Histogram";
import { LineChart } from "./LineChart";
import { TipRow } from "./parts";

// limitShown is the limit when it is near enough to share the axis: within
// twice the largest value.
export const limitShown = (values: number[], limit: number) =>
  limit > 0 && limit <= 2 * Math.max(...values) ? limit : undefined;

export function AreaChart({
  head,
  label,
  name,
  points,
  limit,
}: {
  head: ReactNode;
  label: string;
  // What the size is, in the tooltip.
  name: string;
  // At least two, oldest first.
  points: { time: string; bytes: number }[];
  // In bytes, 0 without one.
  limit: number;
}) {
  const times = points.map((p) => Date.parse(p.time));
  const start = times[0];
  const end = lastOf(times);
  const values = points.map((p) => p.bytes);
  const shown = limitShown(values, limit);
  // One unit for the whole axis, so that its ticks are round.
  const most = Math.max(...values, shown ?? 0);
  const [size, unit] = byteUnits.find(([s]) => most >= s) ?? [1, " B"];
  const text = (v: number) => bytesText(v * size);
  return (
    <LineChart
      head={head}
      label={label}
      area
      left={52}
      start={start}
      end={end}
      places={times.map((t) => (t - start) / (end - start))}
      series={[
        {
          name: bytesText(lastOf(values)),
          label: name,
          tone: "sand",
          values: values.map((v) => v / size),
        },
      ]}
      reference={
        shown === undefined
          ? undefined
          : {
              name: `disk limit ${bytesText(shown)}`,
              label: "disk limit",
              value: shown / size,
            }
      }
      titleOf={(i) => dayOf(new Date(times[i]))}
      tickText={(v) => `${v}${unit}`}
      valueText={(v) => text(v ?? 0)}
    >
      {(i) => {
        const change = i > 0 ? values[i] - values[i - 1] : 0;
        return (
          <TipRow
            label="since the point before"
            value={
              i > 0
                ? `${change < 0 ? "−" : "+"}${bytesText(Math.abs(change))}`
                : "—"
            }
          />
        );
      }}
    </LineChart>
  );
}
