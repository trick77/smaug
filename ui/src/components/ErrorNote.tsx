// ErrorNote says a load, or what label names, failed and offers to try again;
// the stale data stays on screen below it.
export function ErrorNote({
  error,
  onRetry,
  stale = false,
  label = "Could not load",
}: {
  error: Error;
  onRetry: () => void;
  stale?: boolean;
  label?: string;
}) {
  return (
    <div role="alert" className="error-note">
      <span>
        {label}: {error.message}
        {stale && <span className="text-muted"> Showing the last data.</span>}
      </span>
      <button type="button" className="btn" onClick={onRetry}>
        Retry
      </button>
    </div>
  );
}
