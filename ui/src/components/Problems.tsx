// Problems: what the apps log at warn and error, each waiting for a decision,
// and below it what was decided before.
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";

import {
  setProblemState,
  ungroupProblem,
  type GroupResult,
  type Problem,
  type ProblemList,
  type ProblemState,
} from "../api/client";
import { toError, type useLoad } from "../load";
import { problemsChanged } from "../problemCount";
import { applyDecision } from "../problems";
import { Link, logsUrl } from "../router";
import { sum } from "../stats";
import { Dot } from "./Dot";
import { ErrorNote } from "./ErrorNote";
import { GroupDialog, problemsText } from "./GroupDialog";
import { RelTime, spanSince, useNow } from "./RelTime";
import { Sparkline } from "./Sparkline";
import { Template } from "./Template";

const shownFirst = 5;
const toastMs = 10_000;
const slotMs = 30 * 60_000;

// trendOf compares the two halves of the time since the problem began, of the
// last 24 hours at most; "" when that is too short or too little to tell.
export function trendOf(p: Problem, now: number): string {
  const slots = Math.min(
    p.hits.length,
    Math.floor((now - Date.parse(p.since)) / slotMs),
  );
  // The hits may be missing while the count is there.
  if (slots < 4 || sum(p.hits) < 10) return "";
  const half = Math.floor(slots / 2);
  const later = sum(p.hits.slice(-half));
  const earlier = sum(p.hits.slice(-2 * half, -half));
  if (later >= 1.5 * earlier && later - earlier >= 5) return "increasing";
  if (earlier >= 1.5 * later && earlier - later >= 5) return "decreasing";
  return "steady";
}

const tones = { error: "bad", warn: "warn" } as const;
const toneOf = (level: Problem["level"]) =>
  level === "error" || level === "warn" ? tones[level] : undefined;

function Facts({
  problem: p,
  uncounted,
}: {
  problem: Problem;
  // Its count says nothing.
  uncounted: boolean;
}) {
  const now = useNow();
  const trend = trendOf(p, now);
  return (
    <p className="pb-facts">
      For {spanSince(p.since, now)}
      {!uncounted &&
        (p.count === 0
          ? ", none in the last 24 h"
          : `, ${p.count.toLocaleString("en-US")} ${p.count === 1 ? "time" : "times"} in the last 24 h`)}
      {trend && (
        <>
          ,{" "}
          <span className={trend === "increasing" ? "up" : undefined}>
            {trend}
          </span>
        </>
      )}
      .
      {p.lastSeen && (
        <>
          {" "}
          Last <RelTime at={p.lastSeen} />.
        </>
      )}
    </p>
  );
}

type Action = { to: ProblemState; label: string; title?: string };

const known: Action = {
  to: "known",
  label: "Known",
  title: "Seen, it goes on for now. It moves to the list below.",
};
// ifBack is what happens when a done one is logged again: only errors are
// announced.
const ifBack = (p: Problem) =>
  p.level === "error"
    ? "You are told if it comes back."
    : "It is listed as new if it comes back.";
const doneOf = (p: Problem): Action => ({
  to: "done",
  label: "Done",
  title: `Gone from here. ${ifBack(p)}`,
});
const ignore: Action = {
  to: "ignored",
  label: "Ignore",
  title: "Never tell me about this again. The lines stay in the logs.",
};

// actionsOf leaves "Known" out where Smaug cannot tell the level: it would
// change nothing.
function actionsOf(p: Problem): Action[] {
  const done = doneOf(p);
  switch (p.state) {
    case "ignored":
      return [{ to: "known", label: "Stop ignoring" }];
    case "done":
      return [{ to: "new", label: "Not done" }];
    case "known":
      return [done, ignore];
    default:
      return isProblem(p) ? [known, done, ignore] : [done, ignore];
  }
}

const isProblem = (p: Problem) =>
  p.level === "error" || p.level === "warn" || !!p.doneAt;

const said: Record<ProblemState, string> = {
  new: "New again.",
  known: "Known. It is listed below while it goes on.",
  done: "Done.",
  ignored: "Ignored. Its lines stay in the logs.",
};

// problem is as it was before.
type Decided = { problem: Problem; to: ProblemState };

// Notice is what a toast says, and how to take back what it is about.
type Notice = {
  // Another notice is another toast, with its own ten seconds.
  key: string;
  text: string;
  undo?: () => Promise<void>;
  // The decision it is about, none for a grouping.
  decided?: Decided;
};

function decidedNotice(decided: Decided): Notice {
  const { problem, to } = decided;
  const { id, state, doneAt, since } = problem;
  return {
    decided,
    key: `${id} ${to}`,
    text:
      state === "ignored" && to === "known"
        ? "No longer ignored."
        : to === "done"
          ? `${said.done} ${ifBack(problem)}`
          : said[to],
    undo: () =>
      state === "new" && doneAt
        ? setProblemState(id, state, { doneAt, returnedAt: since })
        : setProblemState(id, state),
  };
}

const groupedNotice = ({ id, members }: GroupResult): Notice => ({
  key: `${id} grouped`,
  text: `Grouped ${problemsText(members)}.`,
  undo: () => ungroupProblem(id),
});

const ungroupedNotice = ({ id }: Problem): Notice => ({
  key: `${id} ungrouped`,
  text: "Ungrouped.",
});

// useDecisions lays the decisions over the loaded problems, until other data
// comes. Where the browser cannot know where a row goes, it loads again.
export function useDecisions(loaded: ReturnType<typeof useLoad<ProblemList>>) {
  // The decisions since the answer over, oldest first. Each is kept by itself,
  // not the list it led to: one taken back leaves the others.
  const [taken, setTaken] = useState<{ over: ProblemList; list: Decided[] }>();
  const { data: answer } = loaded;
  const list = taken && taken.over === answer ? taken.list : [];
  // What a decision is laid over is known only once the hub has saved it.
  const latest = useRef({ loaded, list });
  useLayoutEffect(() => {
    latest.current = { loaded, list };
  });

  // decide answers whether it loads again. from is the answer the row is from.
  const decide = (decided: Decided, from: ProblemList): boolean => {
    problemsChanged();
    const { data, loading, retry } = latest.current.loaded;
    // An answer under way, or one that came meanwhile, may be from before the
    // decision or from after it. One that came back gets another since, which
    // only the hub knows.
    if (
      loading ||
      data !== from ||
      from.truncated ||
      from.uncounted ||
      decided.problem.state === "done" ||
      decided.problem.doneAt
    ) {
      retry();
      return true;
    }
    setTaken((t) => ({
      over: from,
      list: [...(t?.over === from ? t.list : []), decided],
    }));
    return false;
  };
  const undo = (decided: Decided) => {
    problemsChanged();
    const { loaded: now, list } = latest.current;
    setTaken((t) => t && { ...t, list: t.list.filter((d) => d !== decided) });
    if (now.loading || !list.includes(decided)) now.retry();
  };
  // regrouped loads again: only the hub knows a group's rows.
  const regrouped = () => {
    problemsChanged();
    latest.current.loaded.retry();
  };
  return {
    ...loaded,
    data:
      answer &&
      list.reduce((l, d) => applyDecision(l, d.problem, d.to), answer),
    // data without the decisions.
    answer,
    decide,
    undo,
    regrouped,
  };
}

function Item({
  problem: p,
  data,
  stale,
  marked,
  grouped,
  onDecided,
  onUngrouped,
  onGroup,
}: {
  problem: Problem;
  // The answer it is from.
  data: ProblemList;
  stale: boolean;
  // The one a link asked for.
  marked: boolean;
  // It went into a group since data.
  grouped: boolean;
  // Answers whether the problems are loaded again.
  onDecided: (decided: Decided) => boolean;
  onUngrouped: () => void;
  // Asks which words of it vary.
  onGroup: () => void;
}) {
  const [sending, setSending] = useState(false);
  // The answer it was changed in, when the next one is asked for: until that is
  // there the buttons wait.
  const [changedIn, setChangedIn] = useState<ProblemList>();
  const [failure, setFailure] = useState<{ action?: Action; error: Error }>();
  const item = useRef<HTMLLIElement>(null);
  useEffect(() => {
    if (marked) item.current?.scrollIntoView?.({ block: "center" });
  }, [marked]);

  // Without a decision the group is ended.
  const save = async (action?: Action) => {
    setSending(true);
    setFailure(undefined);
    try {
      if (action) {
        await setProblemState(p.id, action.to);
        if (onDecided({ problem: p, to: action.to })) setChangedIn(data);
      } else {
        await ungroupProblem(p.id);
        setChangedIn(data);
        onUngrouped();
      }
    } catch (err) {
      setFailure({ action, error: toError(err) });
    } finally {
      setSending(false);
    }
  };
  const busy = sending || (stale && (grouped || changedIn === data));
  const back = p.state === "new" && p.doneAt;
  return (
    <li ref={item} className={marked ? "pb marked" : "pb"}>
      <div className="pb-line">
        <div className="pb-what">
          <div className="pb-who">
            <b>{p.app}</b>
            {p.hosts.length > 0 && (
              <span className="text-muted">on {p.hosts.join(", ")}</span>
            )}
            <span className="pb-level">
              <Dot tone={toneOf(p.level)} />
              {p.level || "no level"}
            </span>
            {back && (
              <span className="tag tag-back">
                Back after {spanSince(back, Date.parse(p.since))}
              </span>
            )}
            {p.state === "done" && <span className="tag">done</span>}
            {p.group && (
              <span className="tag">
                Group of {p.members.toLocaleString("en-US")}
              </span>
            )}
          </div>
          <p className="pb-msg">{p.line || <Template text={p.template} />}</p>
          {p.group && p.line && (
            <p className="pb-tpl">
              <Template text={p.template} />
            </p>
          )}
          <Facts problem={p} uncounted={data.uncounted} />
        </div>
        <Sparkline
          values={p.hits}
          tone={toneOf(p.level) ?? "muted"}
          label="Lines per 30 min, last 24 h"
        />
        <div className="pb-do">
          <Link
            className="act"
            to={logsUrl({ field: `pattern=${p.id}`, range: "7d" })}
          >
            View lines
          </Link>
          {actionsOf(p).map((action) => (
            <button
              key={action.to}
              type="button"
              className="btn btn-s"
              title={action.title}
              disabled={busy}
              onClick={() => void save(action)}
            >
              {action.label}
            </button>
          ))}
          {p.state !== "done" && (
            <button
              type="button"
              className="btn btn-s"
              title="Merge problems that differ only in words you pick."
              disabled={busy}
              onClick={onGroup}
            >
              Group similar
            </button>
          )}
          {p.group && (
            <button
              type="button"
              className="btn btn-s"
              title="Its problems stand alone again."
              disabled={busy}
              onClick={() => void save()}
            >
              Ungroup
            </button>
          )}
        </div>
      </div>
      {failure && (
        <div className="pb-error">
          <ErrorNote
            label={`Could not save “${failure.action?.label ?? "Ungroup"}”`}
            error={failure.error}
            onRetry={() => void save(failure.action)}
          />
        </div>
      )}
    </li>
  );
}

// Group is one of the closed lists; what is in it is drawn once it is open.
function Group({
  title,
  sub,
  count,
  startOpen,
  children,
}: {
  title: string;
  sub: string;
  count: number;
  startOpen: boolean;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(startOpen);
  if (count === 0) return null;
  return (
    <details open={open} onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary>
        <b>
          {title} ({count})
        </b>
        <span>{sub}</span>
      </summary>
      {open && <ul>{children}</ul>}
    </details>
  );
}

// Toast says what a click did and takes it back where that is possible.
function Toast({
  notice: { text, undo },
  onUndone,
  onClose,
}: {
  notice: Notice;
  onUndone: () => void;
  onClose: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error>();
  useEffect(() => {
    // A failed undo stays until it is read.
    if (busy || error) return;
    const timer = window.setTimeout(onClose, toastMs);
    return () => window.clearTimeout(timer);
  }, [busy, error, onClose]);
  const takeBack = async (undo: () => Promise<void>) => {
    setBusy(true);
    setError(undefined);
    try {
      await undo();
      onUndone();
    } catch (err) {
      setError(toError(err));
      setBusy(false);
    }
  };
  return (
    <div className="toast" role="status">
      <span>{error ? `Could not undo: ${error.message}` : text}</span>
      {undo && (
        <button
          type="button"
          className="act"
          disabled={busy}
          onClick={() => void takeBack(undo)}
        >
          {error ? "Try again" : "Undo"}
        </button>
      )}
      {error && (
        <button type="button" className="act" onClick={onClose}>
          Close
        </button>
      )}
    </div>
  );
}

const headline = (n: number, app: string) =>
  `${n || "No"} new ${n === 1 ? "problem" : "problems"}${app ? ` in ${app}` : ""}`;

export function Problems({
  problems: {
    data,
    answer,
    stale,
    loading,
    error,
    retry,
    decide,
    undo,
    regrouped,
  },
  app,
  asked,
  onApp,
  onRefresh,
}: {
  problems: ReturnType<typeof useDecisions>;
  // The one shown, "" for all.
  app: string;
  // The id a link names, "" without one.
  asked: string;
  onApp: (app: string) => void;
  // Loads the whole page again.
  onRefresh: () => void;
}) {
  // What was chosen for an app's list; another app's starts short again.
  const [choice, setChoice] = useState<{ app: string; full: boolean }>();
  const [notice, setNotice] = useState<Notice>();
  // The one whose words are being picked.
  const [grouping, setGrouping] = useState<Problem>();
  // The last one that went into a group, and the answer it was listed in.
  const [grouped, setGrouped] = useState<{ id: string; in?: ProblemList }>();
  // The same function every time: a new one would start the ten seconds again.
  const closeToast = useCallback(() => setNotice(undefined), []);

  const of = (list: Problem[]) =>
    app ? list.filter((p) => p.app === app) : list;
  const lists = data && {
    fresh: of(data.new),
    known: of(data.known),
    noLevel: of(data.noLevel),
    ignored: of(data.ignored),
  };
  // An earlier answer may be to another link, or to none.
  const answered = !!asked && data?.askedId === asked;
  const single = answered ? data.asked : null;
  // A link to a problem merged into a group since leads to the group.
  const target = single?.id ?? asked;
  const has = (list: Problem[]) => list.some((p) => p.id === target);
  const row = (p: Problem) => (
    <Item
      key={p.id}
      problem={p}
      data={answer!}
      stale={stale}
      marked={p.id === target}
      grouped={grouped?.id === p.id && grouped.in === answer}
      onDecided={(d) => {
        setNotice(decidedNotice(d));
        return decide(d, answer!);
      }}
      onUngrouped={() => {
        setNotice(ungroupedNotice(p));
        regrouped();
      }}
      onGroup={() => setGrouping(p)}
    />
  );
  const names = new Set(
    data &&
      [data.new, data.known, data.noLevel, data.ignored].flatMap((list) =>
        list.map((p) => p.app),
      ),
  );
  if (app) names.add(app);

  // One a link asks for is in view wherever it is listed, else by itself.
  const listed = lists && Object.values(lists).some(has);
  const gone = answered && !single && !stale;
  const full =
    choice?.app === app
      ? choice.full
      : !!lists && lists.fresh.findIndex((p) => p.id === target) >= shownFirst;
  const groups =
    lists &&
    lists.known.length + lists.noLevel.length + lists.ignored.length > 0;
  return (
    <section className="ov-problems" aria-label="Problems">
      <div className="ov-head">
        <div>
          <h1 className="ov-title">
            {lists ? headline(lists.fresh.length, app) : "Problems"}
          </h1>
          <p className="ov-sub">
            Errors and warnings your apps have not logged before, or that came
            back. Mark them done once fixed, or ignore them for good.
          </p>
        </div>
        <div className="ov-ctl">
          <label className="field">
            <span className="field-l">App</span>
            <select
              className={app ? "ctl on" : "ctl"}
              value={app}
              onChange={(e) => onApp(e.target.value)}
            >
              <option value="">All apps</option>
              {[...names].sort().map((name) => (
                <option key={name}>{name}</option>
              ))}
            </select>
          </label>
          <button
            type="button"
            className="btn"
            disabled={loading}
            onClick={onRefresh}
          >
            Refresh
          </button>
        </div>
      </div>
      {error && (
        <ErrorNote
          error={error}
          onRetry={retry}
          stale={!!data}
          label="Could not load the problems"
        />
      )}
      {!lists && loading && (
        <div className="panel">
          <p className="empty">Loading…</p>
        </div>
      )}
      {data?.incomplete && (
        <p className="result">
          The log store is slow: some problems show without their newest line.
        </p>
      )}
      {lists && asked && !listed && (single || gone) && (
        <div className="panel pb-single">
          {single ? (
            <ul>{row(single)}</ul>
          ) : (
            <p className="empty">
              <b>The problem you followed a link to is gone</b>
              The log store no longer has any line of it.
            </p>
          )}
        </div>
      )}
      {lists && lists.fresh.length > 0 && (
        <div className="panel">
          <ul>
            {(full ? lists.fresh : lists.fresh.slice(0, shownFirst)).map(row)}
          </ul>
          {lists.fresh.length > shownFirst && (
            <div className="older">
              <button
                type="button"
                className="btn btn-s"
                onClick={() => setChoice({ app, full: !full })}
              >
                {full ? "Show fewer" : `Show all ${lists.fresh.length}`}
              </button>
            </div>
          )}
        </div>
      )}
      {lists && groups && (
        // Another link opens another group.
        <div className="panel pb-groups" key={target}>
          <Group
            title="Known, still going on"
            sub="You have seen these, and they are still logged."
            count={lists.known.length}
            startOpen={has(lists.known)}
          >
            {lists.known.map(row)}
          </Group>
          <Group
            title="Level unknown"
            sub="Smaug cannot tell whether these are errors."
            count={lists.noLevel.length}
            startOpen={has(lists.noLevel)}
          >
            {lists.noLevel.map(row)}
          </Group>
          <Group
            title="Ignored"
            sub="No messages about these. Their lines stay in the logs."
            count={lists.ignored.length}
            startOpen={has(lists.ignored)}
          >
            {lists.ignored.map(row)}
          </Group>
        </div>
      )}
      {data?.truncated && (
        <p className="result">
          There are more than Smaug lists here. The Logs page finds them all.
        </p>
      )}
      {grouping && (
        <GroupDialog
          key={grouping.id}
          problem={grouping}
          onGrouped={(result) => {
            // Closed while it was saved, another one may be open by now.
            setGrouping((open) => (open === grouping ? undefined : open));
            setGrouped({ id: grouping.id, in: answer });
            setNotice(groupedNotice(result));
            regrouped();
          }}
          onClose={() => setGrouping(undefined)}
        />
      )}
      {notice && (
        <Toast
          key={notice.key}
          notice={notice}
          onUndone={() => {
            // Another notice's toast may have come meanwhile.
            setNotice((n) => (n === notice ? undefined : n));
            if (notice.decided) undo(notice.decided);
            else regrouped();
          }}
          onClose={closeToast}
        />
      )}
    </section>
  );
}
