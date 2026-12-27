// Heatmap: lines per hour by weekday and hour of day, in one hue.
import { useState } from "react";

import { compact, full, signedText, sum } from "../../stats";
import { pad } from "../Histogram";
import { Frame, Tip, TipRow } from "./parts";
import { heatColor, px, useWidth } from "./scale";

const names = "Mon Tue Wed Thu Fri Sat Sun".split(" ");
const left = 38;
const steps = [0, 0.2, 0.4, 0.6, 0.8, 1];

export function Heatmap({
  cells,
}: {
  // Monday first, 24 hours each; null where none fell.
  cells: (number | null)[][];
}) {
  const [ref, width] = useWidth();
  const [active, setActive] = useState<{ row: number; hour: number }>();
  const values = cells.flat().filter((v) => v !== null);
  const low = Math.min(...values);
  const high = Math.max(...values);
  const mean = sum(values) / values.length;
  const cellWidth = (width - left) / 24;
  const cellHeight = Math.max(18, Math.min(26, cellWidth * 0.62));
  const place = (row: number, hour: number) => ({
    x: px(left + hour * cellWidth + 1),
    y: px(row * cellHeight + 1),
    width: px(cellWidth - 2),
    height: px(cellHeight - 2),
    rx: 2,
  });
  const value = active && cells[active.row][active.hour];
  const row = cells.findIndex((r) => r.includes(high));
  const busiest = `${names[row]} ${pad(cells[row].indexOf(high))}:00`;
  return (
    <>
      <div className="hist-head">
        <span>
          <b>{compact(mean)}</b> lines per hour on average
        </span>
        <span className="heat-legend">
          {compact(low)}
          <i>
            {steps.map((s) => (
              <span key={s} style={{ background: heatColor(s) }} />
            ))}
          </i>
          {compact(high)}
        </span>
      </div>
      <Frame
        boxRef={ref}
        width={width}
        height={Math.ceil(7 * cellHeight + 20)}
        label={`Lines per hour by weekday and hour of day: ${full(mean)} on average, from ${full(low)} to ${full(high)}, most on ${busiest}`}
        onPoint={(p) => {
          const hour = p ? Math.floor((p.x - left) / cellWidth) : -1;
          const at = p ? Math.floor(p.y / cellHeight) : -1;
          const inside = hour >= 0 && hour < 24 && at >= 0 && at < 7;
          setActive(inside ? { row: at, hour } : undefined);
        }}
        above={
          active && (
            <Tip
              title={`${names[active.row]} ${pad(active.hour)}:00 – ${pad((active.hour + 1) % 24)}:00`}
              from={left + active.hour * cellWidth}
              to={left + (active.hour + 1) * cellWidth}
              top={(active.row + 1) * cellHeight + 4}
            >
              <TipRow
                label="lines per hour"
                value={typeof value === "number" ? full(value) : "—"}
              />
              {typeof value === "number" && mean > 0 && (
                <TipRow
                  label="against the average"
                  value={`${signedText((value / mean - 1) * 100, 0)} %`}
                />
              )}
            </Tip>
          )
        }
      >
        {cells.map((hours, r) => (
          <g key={names[r]}>
            <text
              className="c-label is-quiet"
              x="0"
              y={px(r * cellHeight + cellHeight / 2 + 4)}
            >
              {names[r]}
            </text>
            {hours.map(
              (v, h) =>
                v !== null && (
                  <rect
                    key={h}
                    {...place(r, h)}
                    fill={heatColor((v - low) / (high - low || 1))}
                  />
                ),
            )}
          </g>
        ))}
        {Array.from({ length: 8 }, (_, i) => (
          <text
            key={i}
            className="c-xtick"
            x={place(0, i * 3).x}
            y={px(7 * cellHeight + 15)}
          >
            {pad(i * 3)}
          </text>
        ))}
        {active && (
          <rect className="c-cell-hl" {...place(active.row, active.hour)} />
        )}
      </Frame>
    </>
  );
}
