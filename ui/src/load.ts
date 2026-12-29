// Loading for a page that says itself when: on a change, on a click, or with
// usePoll. Unlike data.ts, it knows whether the user asked: what comes by itself
// must not make anything on the page appear, go or move.
import { useEffect, useReducer, useState } from "react";

import { held, onFree } from "./data";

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

// Its identity tells one request from any other.
type Request<T> = {
  load: () => Promise<T>;
  kind: string;
  key: string;
  // The user asked for it. What comes by itself neither starts nor answers while
  // something holds.
  asked: boolean;
};

type Result<T> = { request?: Request<T>; data: T; at: number; asked: boolean };

type State<T> = {
  trigger: unknown;
  request: Request<T>;
  loading: boolean;
  // The user waits for the request: asked for it, came to the page, or asked
  // while it was under way.
  busy: boolean;
  // The user asked while it was under way: it counts as asked for.
  joined: boolean;
  result?: Result<T>;
  // The failure to tell, over once a later request that came by itself
  // succeeded: it stays, or what is below it would move.
  note?: { error: Error; over: boolean };
  // A failure of a request nobody asked for, while there is data to show.
  late?: Error;
};

type Action<T> =
  | {
      type: "ask";
      load: () => Promise<T>;
      trigger: unknown;
      kind: string;
      key: string;
      asked: boolean;
    }
  | { type: "retry" }
  | { type: "reload" }
  | { type: "refresh" }
  | { type: "hide" }
  | { type: "answer"; request: Request<T>; data: T; at: number }
  | { type: "fail"; request: Request<T>; error: Error };

function reduce<T>(s: State<T>, a: Action<T>): State<T> {
  const asked = s.request.asked || s.joined;
  // begin is another request, whatever is under way.
  const begin = (request: Request<T>): State<T> => ({
    ...s,
    request,
    loading: true,
    busy: request.asked || (s.loading && s.busy),
    // One the user waits for is not forgotten with the request it replaces.
    joined: !request.asked && s.loading && asked,
    note: request.asked ? undefined : s.note,
  });
  switch (a.type) {
    case "ask": {
      const { load, kind, key, trigger } = a;
      const next = { ...s, trigger };
      // The same question under way will do.
      if (s.loading && load === s.request.load)
        return a.asked
          ? { ...next, busy: true, joined: true, note: undefined }
          : next;
      return { ...begin({ load, kind, key, asked: a.asked }), trigger };
    }
    case "retry":
      return begin({ ...s.request, asked: true });
    case "reload":
      return begin({ ...s.request, asked: false });
    case "refresh":
      return s.loading ? s : begin({ ...s.request, asked: false });
    case "hide":
      return { ...s, note: undefined };
    case "answer":
      if (a.request !== s.request) return s;
      return {
        ...s,
        loading: false,
        busy: false,
        joined: false,
        result: { request: a.request, data: a.data, at: a.at, asked },
        note:
          s.note && s.result && !asked ? { ...s.note, over: true } : undefined,
        late: undefined,
      };
    case "fail":
      if (a.request !== s.request) return s;
      return {
        ...s,
        loading: false,
        busy: false,
        joined: false,
        ...(asked || !s.result
          ? { note: { error: a.error, over: false }, late: undefined }
          : { late: a.error }),
      };
  }
}

// useLoad loads on mount, whenever load or trigger changes, and on retry. The
// previous data stays until the next is there; an answer to an earlier request
// is dropped. With a kind it begins with the last answer to the same key. asked
// is whether a change of load or trigger is the user's doing.
export function useLoad<T>(
  load: () => Promise<T>,
  trigger: unknown,
  kind = "",
  key = "",
  asked = true,
) {
  const [s, dispatch] = useReducer(reduce<T>, undefined, (): State<T> => {
    const last = kept.get(kind);
    return {
      trigger,
      request: { load, kind, key, asked: false },
      loading: true,
      busy: true,
      joined: false,
      result:
        last?.key === key
          ? { data: last.data as T, at: last.at, asked: false }
          : undefined,
    };
  });
  const { request, result, note } = s;
  if (request.load !== load || s.trigger !== trigger)
    dispatch({ type: "ask", load, trigger, kind, key, asked });

  useEffect(() => {
    let live = true;
    let forgo = () => {};
    const waits = () => !request.asked && held();
    const start = () => {
      // What came while something held may be from before a change being saved,
      // and would move what is open: asked for again, once free.
      const settle = (show: () => void) => {
        if (!live) return;
        if (waits()) forgo = onFree(start);
        else show();
      };
      request.load().then(
        (data) =>
          settle(() => {
            const at = Date.now();
            if (request.kind)
              kept.set(request.kind, { key: request.key, data, at });
            dispatch({ type: "answer", request, data, at });
          }),
        (err: unknown) =>
          settle(() =>
            dispatch({ type: "fail", request, error: toError(err) }),
          ),
      );
    };
    if (waits()) forgo = onFree(start);
    else start();
    return () => {
      live = false;
      forgo();
    };
  }, [request]);

  return {
    data: result?.data,
    at: result?.at,
    // Whether the user asked for data, for useSettled.
    asked: !!result?.asked,
    // Whether data answers an earlier request.
    stale: result?.request !== request,
    loading: s.loading,
    busy: s.busy,
    error: note?.error,
    // error is over: a later request succeeded by itself.
    recovered: !!note?.over,
    // hide takes error away.
    hide: () => dispatch({ type: "hide" }),
    late: s.late,
    retry: () => dispatch({ type: "retry" }),
    // reload asks again by itself, whatever is under way.
    reload: () => dispatch({ type: "reload" }),
    // refresh is for usePoll: never a second request beside one under way.
    refresh: () => dispatch({ type: "refresh" }),
  };
}

// useSettled is what a page shows of the answers. One the user asked for shows
// plainly; one that came by itself is settled into what is shown, whose answer
// was of. show brings the latest answer up plainly.
export function useSettled<T, S>(
  { data, asked }: { data: T | undefined; asked: boolean },
  plain: (data: T) => S,
  settle: (shown: S, next: T, of: T) => S,
): { shown: S | undefined; show: () => void } {
  const [base, setBase] = useState<{ of: T; shown: S }>();
  let now = base;
  if (data !== undefined && base?.of !== data) {
    now = {
      of: data,
      shown: base && !asked ? settle(base.shown, data, base.of) : plain(data),
    };
    setBase(now);
  }
  return {
    shown: now?.shown,
    show: () => {
      if (data !== undefined) setBase({ of: data, shown: plain(data) });
    },
  };
}
