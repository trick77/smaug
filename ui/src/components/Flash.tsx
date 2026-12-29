// Flash is a figure that lights up once when a refresh changed it.
import { useState } from "react";

export function Flash({
  children: text,
  of = "",
}: {
  children: string;
  // What it is a figure of: another range's is no change.
  of?: string;
}) {
  const [last, setLast] = useState({ text, of, changes: 0 });
  if (last.text !== text || last.of !== of)
    setLast({ text, of, changes: last.of === of ? last.changes + 1 : 0 });
  // Another key is another element: its animation begins anew.
  return (
    <span key={last.changes} className={last.changes > 0 ? "flash" : undefined}>
      {text}
    </span>
  );
}
