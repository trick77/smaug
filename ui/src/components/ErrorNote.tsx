// ErrorNote says a load, or what label names, failed and offers to try again;
// the stale data stays on screen below it.
export function ErrorNote({
  error,
  onRetry,
  onHide,
  stale = false,
  recovered = false,
  label = "Could not load",
}: {
  error: Error;
  onRetry: () => void;
  onHide?: () => void;
  stale?: boolean;
  // It has loaded by itself since: the note only keeps its place.
  recovered?: boolean;
  label?: string;
}) {
  if (recovered)
    return (
      <div className="error-note over">
        <span className="text-muted">
          {label}: {error.message} (has loaded since)
        </span>
        <button type="button" className="btn" onClick={onHide}>
          Hide
        </button>
      </div>
    );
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
