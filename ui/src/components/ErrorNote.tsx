// ErrorNote says a load failed and offers to try again; the stale data stays
// on screen below it.
export function ErrorNote({
  error,
  onRetry,
  stale = false,
}: {
  error: Error;
  onRetry: () => void;
  stale?: boolean;
}) {
  return (
    <div role="alert" className="error-note">
      <span>
        Could not load: {error.message}
        {stale && <span className="text-muted"> Showing the last data.</span>}
      </span>
      <button type="button" className="btn" onClick={onRetry}>
        Retry
      </button>
    </div>
  );
}
