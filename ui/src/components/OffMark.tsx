// OffMark is a power symbol for what is off as expected: a state, not a
// severity, so it has no status colour.
export function OffMark({ label }: { label: string }) {
  return (
    <span className="offmark" role="img" aria-label={label} title={label}>
      <svg
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth="2"
        strokeLinecap="round"
        strokeLinejoin="round"
        aria-hidden="true"
      >
        <path d="M7 6a7.75 7.75 0 1 0 10 0" />
        <path d="M12 4v8" />
      </svg>
    </span>
  );
}
