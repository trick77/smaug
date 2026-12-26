// Sparkline is a table row's small chart, one column per value.
export function Sparkline({
  values,
  floor = 1,
  tone = "bad",
  label,
}: {
  values: number[];
  // The least value a full column stands for: keeps a row of ones and twos
  // from filling the height.
  floor?: number;
  tone?: "bad" | "warn" | "muted";
  label: string;
}) {
  const max = Math.max(1, floor, ...values);
  const width = Math.max(1, values.length * 5 - 1);
  return (
    <svg
      className={`spark spark-${tone}`}
      role="img"
      aria-label={label}
      viewBox={`0 0 ${width} 20`}
      preserveAspectRatio="none"
    >
      <rect className="base" y={19} width={width} height={1} />
      {values.map((v, i) => {
        if (v <= 0) return null;
        const h = Math.max(2, (v / max) * 20);
        return <rect key={i} x={i * 5} y={20 - h} width={4} height={h} />;
      })}
    </svg>
  );
}
