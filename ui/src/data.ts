// Data loading: useApi fetches, refetches every half minute, and keeps the last
// answer on screen while the next one loads or fails.
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

export const refreshMs = 30_000;

// What must not be disturbed by a refresh that comes by itself: a change being
// saved, an open menu or dialog. Counted here, not in a component: a save goes
// on when its page is left.
let holds = 0;
const waiting = new Set<() => void>();

export const held = () => holds > 0;

// hold keeps the refreshes back until the function it returns is called.
export function hold(): () => void {
  let released = false;
  holds++;
  return () => {
    if (released) return;
    released = true;
    holds--;
    if (holds > 0) return;
    const all = [...waiting];
    waiting.clear();
    all.forEach((run) => run());
  };
}

// useHold holds as long as on.
export function useHold(on: boolean) {
  useLayoutEffect(() => (on ? hold() : undefined), [on]);
}

// onFree calls run once nothing holds any more. The function it returns takes
// that back.
export function onFree(run: () => void): () => void {
  // Its own, the same run may wait twice.
  const once = () => run();
  waiting.add(once);
  return () => {
    waiting.delete(once);
  };
}

// usePoll calls run every refreshMs after since last changed, or after the
// mount: only while the tab is in view and nothing holds, else as soon as both
// are so again.
export function usePoll(run: () => void, since: unknown) {
  const latest = useRef(run);
  useLayoutEffect(() => {
    latest.current = run;
  });
  useEffect(() => {
    let last = Date.now();
    let due = false;
    let forgo = () => {};
    let timer = 0;
    const go = () => {
      due = document.hidden;
      if (due) return;
      forgo();
      if (held()) {
        forgo = onFree(go);
        return;
      }
      last = Date.now();
      window.clearInterval(timer);
      timer = window.setInterval(go, refreshMs);
      latest.current();
    };
    // A hidden tab's timers may run late.
    const onVisible = () => {
      if (due || Date.now() - last >= refreshMs) go();
    };
    timer = window.setInterval(go, refreshMs);
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      window.clearInterval(timer);
      forgo();
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [since]);
}

export type ApiState<T> = {
  data: T | undefined;
  error: Error | undefined;
  reload: () => void;
};

// useApi runs fetcher on mount, with every usePoll and on reload. fetcher must
// be stable: a module function, or one from useCallback.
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

  usePoll(reload, tick);

  return { data: result.data, error: result.error, reload };
}
