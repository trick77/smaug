// Data loading: useApi fetches, refetches every half minute, and keeps the last
// answer on screen while the next one loads or fails.
import { useCallback, useEffect, useState } from "react";

export const refreshMs = 30_000;

export type ApiState<T> = {
  data: T | undefined;
  error: Error | undefined;
  reload: () => void;
};

// useApi runs fetcher on mount, every refreshMs and on reload. fetcher must be
// stable: a module function, or one from useCallback.
export function useApi<T>(fetcher: () => Promise<T>): ApiState<T> {
  const [tick, setTick] = useState(0);
  const [result, setResult] = useState<{ data?: T; error?: Error }>({});
  const reload = useCallback(() => setTick((t) => t + 1), []);

  useEffect(() => {
    let live = true;
    fetcher().then(
      (data) => {
        if (live) setResult({ data });
      },
      (err: unknown) => {
        if (!live) return;
        const error = err instanceof Error ? err : new Error(String(err));
        setResult((r) => ({ data: r.data, error }));
      },
    );
    return () => {
      live = false;
    };
  }, [fetcher, tick]);

  useEffect(() => {
    const timer = window.setInterval(reload, refreshMs);
    return () => window.clearInterval(timer);
  }, [reload]);

  return { data: result.data, error: result.error, reload };
}
