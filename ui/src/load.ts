// Loading for a page that nothing refetches by itself, unlike data.ts.
import { useEffect, useMemo, useState } from "react";

export const toError = (err: unknown) =>
  err instanceof Error ? err : new Error(String(err));

// Kept is an answer, the question it is to and when it came, by this browser's
// clock.
type Kept = { key: string; data: unknown; at: number };

// The last answer of each kind, for as long as the page is open: a page one
// comes back to shows it at once. Only in memory, they hold log lines.
const kept = new Map<string, Kept>();

// forget drops the last answer of a kind, once something is known that it does
// not say.
export const forget = (kind: string) => void kept.delete(kind);
export const forgetAll = () => kept.clear();

type Result<T> = { request?: object; data: T; at: number };

// useLoad loads on mount, whenever load or trigger changes, and on retry. The
// previous data stays until the next is there; an answer to an earlier request
// is dropped. With a kind it begins with the last answer to the same key.
export function useLoad<T>(
  load: () => Promise<T>,
  trigger: unknown,
  kind = "",
  key = "",
) {
  const [attempt, setAttempt] = useState(0);
  // Its identity tells one request from any other.
  const request = useMemo(
    () => ({ load, trigger, attempt, kind, key }),
    [load, trigger, attempt, kind, key],
  );
  const [result, setResult] = useState<Result<T> | undefined>(() => {
    const last = kept.get(kind);
    return last?.key === key
      ? { data: last.data as T, at: last.at }
      : undefined;
  });
  const [failure, setFailure] = useState<{ request: object; error: Error }>();
  useEffect(() => {
    let live = true;
    request.load().then(
      (data) => {
        if (!live) return;
        const at = Date.now();
        if (request.kind)
          kept.set(request.kind, { key: request.key, data, at });
        setResult({ request, data, at });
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
    at: result?.at,
    stale,
    loading: stale && !error,
    error,
    retry: () => setAttempt((n) => n + 1),
  };
}
