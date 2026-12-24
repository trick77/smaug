import type { ReactNode } from "react";

// Cell is a table cell labelled by its column: on a phone the table turns into
// cards and the label sits left of the one wrapped value.
export function Cell({
  label,
  className,
  colSpan,
  children,
}: {
  label?: string;
  className?: string;
  colSpan?: number;
  children: ReactNode;
}) {
  return (
    <td data-label={label} className={className} colSpan={colSpan}>
      <div>{children}</div>
    </td>
  );
}
