// RankBars: rows by their lines, a bar split by level each.
import { useId, useState } from "react";

import type { LevelTotals } from "../../api/client";
import { Link } from "../../router";
import { compact, full, levels, percentText, totalOf } from "../../stats";
import { Frame, Hatch, Tip, TipRow } from "./parts";
import { px, rightRound, useWidth } from "./scale";

const rowHeight = 30;
const barHeight = 12;

export type RankRow = {
  name: string;
  // The rest's sum, not one of its kind.
  other: boolean;
  // Where the row leads.
  to?: string;
} & LevelTotals;

export type RankColumn = {
  name: string;
  // Its name where there is little room.
  short: string;
  text: (row: RankRow) => string;
};

export function RankBars({
  label,
  rows,
  total,
  columns = [],
}: {
  label: string;
  rows: RankRow[];
  // The lines of all rows.
  total: number;
  // Further figures, at the right.
  columns?: RankColumn[];
}) {
  const [ref, width] = useWidth();
  const [active, setActive] = useState<number>();
  const [pointer, setPointer] = useState(0);
  const id = useId();
  const narrow = width < 440;
  const nameWidth = narrow ? 88 : 128;
  const columnWidth = narrow ? 46 : 64;
  const headHeight = columns.length > 0 ? 22 : 0;
  // Room for the number at the bar's end.
  const barMax = Math.max(
    20,
    width - nameWidth - 56 - columns.length * columnWidth,
  );
  const most = Math.max(1, ...rows.map((r) => totalOf(r)));
  const columnX = (k: number) => width - (columns.length - 1 - k) * columnWidth;
  const at = active !== undefined && active < rows.length ? active : undefined;

  const bar = (row: RankRow, y: number) => {
    const shown = levels.filter((l) => row[l.key] > 0);
    let x = nameWidth;
    return shown.map(({ key }, k) => {
      const from = x;
      const w = (row[key] / most) * barMax;
      x += w;
      return (
        <rect
          key={key}
          className={`seg-${key}`}
          fill={key === "none" ? `url(#${id}hatch)` : undefined}
          x={px(from)}
          y={y}
          width={px(Math.max(1, w - (k < shown.length - 1 ? 2 : 0)))}
          height={barHeight}
        />
      );
    });
  };

  return (
    <Frame
      boxRef={ref}
      width={width}
      height={headHeight + rows.length * rowHeight}
      label={label}
      onPoint={(p) => {
        const i = p ? Math.floor((p.y - headHeight) / rowHeight) : -1;
        setActive(i >= 0 && i < rows.length ? i : undefined);
        if (p) setPointer(p.x);
      }}
      above={
        <>
          <ul>
            {rows.map((row, i) => (
              <li
                key={i}
                className="rank-row"
                style={{ top: headHeight + i * rowHeight, height: rowHeight }}
              >
                {row.to ? (
                  <Link to={row.to}>
                    <span style={{ width: nameWidth - 10 }}>{row.name}</span>
                  </Link>
                ) : (
                  <span
                    className={row.other ? "text-muted" : undefined}
                    style={{ width: nameWidth - 10 }}
                  >
                    {row.name}
                  </span>
                )}
              </li>
            ))}
          </ul>
          {at !== undefined && (
            <Tip
              title={rows[at].name}
              from={pointer}
              to={pointer}
              top={headHeight + (at + 1) * rowHeight + 2}
            >
              <TipRow label="lines" value={full(totalOf(rows[at]))} />
              {levels.map(({ key, label: level }) => (
                <TipRow
                  key={key}
                  mark={<i className={`sw sw-${key}`} />}
                  label={level}
                  value={full(rows[at][key])}
                  zero={rows[at][key] === 0}
                />
              ))}
              <div className="tip-sep">
                <TipRow
                  label="share of all lines"
                  value={percentText((100 * totalOf(rows[at])) / (total || 1))}
                />
              </div>
            </Tip>
          )}
        </>
      }
    >
      <defs>
        <Hatch id={`${id}hatch`} />
      </defs>
      {at !== undefined && (
        <rect
          className="c-hl"
          x="-8"
          y={headHeight + at * rowHeight}
          width={width + 16}
          height={rowHeight}
          rx="4"
        />
      )}
      {columns.map((c, k) => (
        <text
          key={c.name}
          className="c-head"
          x={columnX(k)}
          y="12"
          textAnchor="end"
        >
          {narrow ? c.short : c.name}
        </text>
      ))}
      {rows.map((row, i) => {
        const y = headHeight + i * rowHeight;
        const barY = y + (rowHeight - barHeight) / 2;
        const lines = totalOf(row);
        const w = Math.max(1, (lines / most) * barMax);
        return (
          <g key={i}>
            <clipPath id={`${id}${i}`}>
              <path d={rightRound(nameWidth, barY, w, barHeight)} />
            </clipPath>
            <g clipPath={`url(#${id}${i})`}>{bar(row, barY)}</g>
            <text
              className="c-label is-num"
              x={px(nameWidth + w + 8)}
              y={y + rowHeight / 2 + 4}
            >
              {compact(lines)}
            </text>
            {columns.map((c, k) => (
              <text
                key={c.name}
                className="c-label is-quiet is-num"
                x={columnX(k)}
                y={y + rowHeight / 2 + 4}
                textAnchor="end"
              >
                {c.text(row)}
              </text>
            ))}
          </g>
        );
      })}
    </Frame>
  );
}
