// Loading for a page that nothing refetches by itself, unlike data.ts.
import { useEffect, useMemo, useState } from "react";

export const toError = (err: unknown) =>
  err instanceof Error ? err : new Error(String(err));

// useLoad loads on mount, whenever load or trigger changes, and on retry. The
// previous data stays until the next is there; an answer to an earlier request
// is dropped.
export function useLoad<T>(load: () => Promise<T>, trigger: unknown) {
  const [attempt, setAttempt] = useState(0);
  // Its identity tells one request from any other.
  const request = useMemo(
    () => ({ load, trigger, attempt }),
    [load, trigger, attempt],
  );
  const [result, setResult] = useState<{ request: object; data: T }>();
  const [failure, setFailure] = useState<{ request: object; error: Error }>();
  useEffect(() => {
    let live = true;
    request.load().then(
      (data) => {
        if (live) setResult({ request, data });
      },
      (err: unknown) => {
        if (live) setFailure({ request, error: toError(err) });
      },
    );
    return () => {
      live = false;
    };
  }, [request]);

  const error = failure?.request === request ? failure.error : undefined;
  // Whether data answers an earlier request.
  const stale = result?.request !== request;
  return {
    data: result?.data,
    stale,
    loading: stale && !error,
    error,
    retry: () => setAttempt((n) => n + 1),
  };
}
