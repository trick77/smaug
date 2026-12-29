// StatTile: one figure with its name above and a note below.
import type { ReactNode } from "react";

import { lastOf } from "../../stats";
import { px } from "./scale";

export function StatTile({
  label,
  value,
  unit,
  note,
  spark,
  from,
  children,
}: {
  label: string;
  // undefined while it loads, null when nobody knows it.
  value: string | null | undefined;
  unit?: string;
  // A second, quiet line, as how old the figure is.
  note?: string;
  // A small chart to the right of the figure.
  spark?: ReactNode;
  // The narrowest screen it shows on, a phone without it.
  from?: "tablet" | "desktop";
  children?: ReactNode;
}) {
  return (
    <div
      className={from ? `tile from-${from}` : "tile"}
      role="group"
      aria-label={label}
    >
      <div className="tile-l">{label}</div>
      <div className="tile-row">
        <div className="tile-v">
          {value === undefined ? (
            <span className="skeleton" />
          ) : (
            <>
              {value ?? "—"}
              {value !== null && unit && <small>{unit}</small>}
            </>
          )}
        </div>
        {spark}
      </div>
      {/* As high without a note: nothing jumps when the figure comes. */}
      <div className="tile-d">{children || <>&nbsp;</>}</div>
      {note && <div className="tile-d">{note}</div>}
    </div>
  );
}

// TileSpark is a tile's small line, its last point marked.
export function TileSpark({
  values,
  label,
}: {
  values: number[];
  label: string;
}) {
  const low = Math.min(...values);
  const high = Math.max(...values);
  const x = (i: number) => px(4 + (i * 76) / Math.max(1, values.length - 1));
  // A flat line runs through the middle.
  const y = (v: number) =>
    high > low ? px(16 - ((v - low) / (high - low)) * 12) : 10;
  // One point is no course.
  if (values.length < 2) return null;
  return (
    <svg
      className="tile-spark"
      viewBox="0 0 84 20"
      role="img"
      aria-label={label}
    >
      <polyline points={values.map((v, i) => `${x(i)},${y(v)}`).join(" ")} />
      <circle cx={x(values.length - 1)} cy={y(lastOf(values))} r="4" />
    </svg>
  );
}
