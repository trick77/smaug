import type { ReactNode } from "react";

// Empty is the quiet line a list shows when it has nothing to list.
export function Empty({ children }: { children: ReactNode }) {
  return <p className="empty">{children}</p>;
}

// SkeletonRows stand in for table rows while the first answer loads.
export function SkeletonRows({
  cols,
  rows = 4,
}: {
  cols: number;
  rows?: number;
}) {
  return (
    <>
      {Array.from({ length: rows }, (_, r) => (
        <tr key={r} className="skeleton-row" aria-hidden="true">
          {Array.from({ length: cols }, (_, c) => (
            <td key={c}>
              <span className="skeleton" />
            </td>
          ))}
        </tr>
      ))}
    </>
  );
}
