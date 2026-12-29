// Problems: what the apps log at warn and error, each waiting for a decision,
// and below it what was decided before.
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";

import {
  setProblemState,
  ungroupProblem,
  type GroupResult,
  type Problem,
  type ProblemList,
  type ProblemState,
} from "../api/client";
import { toError, type useLoad } from "../load";
import { printable } from "../printable";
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

type RowProps = {
  problem: Problem;
  // The answer it is from.
  data: ProblemList;
  stale: boolean;
  // It went into a group since data, or is one that ends or has ended, from
  // whichever of its rows: the buttons wait.
  regrouped: boolean;
  onUngroup: () => Promise<void>;
};

// useSave saves what a row's buttons do.
function useSave({
  problem: p,
  data,
  stale,
  regrouped,
  onUngroup,
  onDecided,
}: RowProps & {
  // Answers whether the problems are loaded again.
  onDecided?: (decided: Decided) => boolean;
}) {
  const [sending, setSending] = useState(false);
  // The answer it was decided on in, when the next one is asked for: until that
  // is there the buttons wait.
  const [changedIn, setChangedIn] = useState<ProblemList>();
  const [failure, setFailure] = useState<{ action?: Action; error: Error }>();
  // Without a decision the group is ended.
  const save = async (action?: Action) => {
    setSending(true);
    setFailure(undefined);
    try {
      if (action) {
        await setProblemState(p.id, action.to);
        if (onDecided?.({ problem: p, to: action.to })) setChangedIn(data);
      } else {
        await onUngroup();
      }
    } catch (err) {
      setFailure({ action, error: toError(err) });
    } finally {
      setSending(false);
    }
  };
  return {
    save,
    busy: sending || regrouped || (stale && changedIn === data),
    // Its Retry waits like the buttons.
    failed: failure && !regrouped && (
      <div className="pb-error">
        <ErrorNote
          label={`Could not save “${failure.action?.label ?? "Ungroup"}”`}
          error={failure.error}
          onRetry={() => void save(failure.action)}
        />
      </div>
    ),
  };
}

type MenuItem = { label: string; title: string; run: () => void };

// place puts the menu below its button, or above it where the window ends.
function place(menu: HTMLElement, button: DOMRect) {
  const margin = 8;
  const gap = 6;
  const { width, height } = menu.getBoundingClientRect();
  const { clientWidth, clientHeight } = document.documentElement;
  const within = (at: number, size: number, room: number) =>
    Math.max(margin, Math.min(at, room - margin - size));
  const below = button.bottom + gap;
  const top =
    below + height > clientHeight - margin ? button.top - gap - height : below;
  menu.style.top = `${within(top, height, clientHeight)}px`;
  menu.style.left = `${within(button.right - width, width, clientWidth)}px`;
}

// More holds a row's rare actions. Its menu lies outside the panel, which would
// clip it.
function More({ items, disabled }: { items: MenuItem[]; disabled: boolean }) {
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);

  // The focus goes back first: a dialog that an item opens returns it to where
  // it was, and Tab goes on from there.
  const close = useCallback(() => {
    button.current?.focus({ preventScroll: true });
    setOpen(false);
  }, []);
  useLayoutEffect(() => {
    if (!open) return;
    place(menu.current!, button.current!.getBoundingClientRect());
    menu.current!.querySelector("button")?.focus({ preventScroll: true });
    const onPointerDown = ({ target }: PointerEvent) => {
      const inside = [menu, button].some((el) =>
        el.current?.contains(target as Node),
      );
      if (!inside) close();
    };
    window.addEventListener("pointerdown", onPointerDown, true);
    window.addEventListener("scroll", close, true);
    window.addEventListener("resize", close);
    return () => {
      window.removeEventListener("pointerdown", onPointerDown, true);
      window.removeEventListener("scroll", close, true);
      window.removeEventListener("resize", close);
    };
  }, [open, close]);

  const onKeyDown = (e: KeyboardEvent) => {
    if (e.key === "Escape" || e.key === "Tab") {
      close();
      return;
    }
    const all = [...menu.current!.querySelectorAll("button")];
    const at = all.indexOf(document.activeElement as HTMLButtonElement);
    const to = {
      ArrowDown: (at + 1) % all.length,
      ArrowUp: at > 0 ? at - 1 : all.length - 1,
      Home: 0,
      End: all.length - 1,
    }[e.key];
    if (to === undefined) return;
    e.preventDefault();
    all[to].focus();
  };

  if (items.length === 0) return null;
  return (
    <>
      <button
        ref={button}
        type="button"
        className="btn btn-s btn-more"
        aria-label="More actions"
        aria-haspopup="menu"
        aria-expanded={open}
        disabled={disabled}
        onClick={() => (open ? close() : setOpen(true))}
      >
        ⋯
      </button>
      {open &&
        createPortal(
          <div
            ref={menu}
            className="menu"
            role="menu"
            aria-label="More actions"
            tabIndex={-1}
            onKeyDown={onKeyDown}
          >
            {items.map(({ label, title, run }) => (
              <button
                key={label}
                type="button"
                role="menuitem"
                tabIndex={-1}
                title={title}
                onClick={() => {
                  close();
                  run();
                }}
              >
                {label}
              </button>
            ))}
          </div>,
          document.body,
        )}
    </>
  );
}

const ungroupTitle = "Its problems stand alone again.";

function Level({ of: { level } }: { of: Problem }) {
  return (
    <span className="pb-level">
      <Dot tone={toneOf(level)} />
      {level || "no level"}
    </span>
  );
}

function ViewLines({ of: { id } }: { of: Problem }) {
  return (
    <Link className="act" to={logsUrl({ field: `pattern=${id}`, range: "7d" })}>
      View lines
    </Link>
  );
}

function Item({
  marked,
  onGroup,
  ...props
}: Parameters<typeof useSave>[0] & {
  // The one a link asked for.
  marked: boolean;
  // Asks which words of it vary.
  onGroup: () => void;
}) {
  const { problem: p, data } = props;
  const { save, busy, failed } = useSave(props);
  const item = useRef<HTMLLIElement>(null);
  useEffect(() => {
    if (marked) item.current?.scrollIntoView?.({ block: "center" });
  }, [marked]);

  const rare: MenuItem[] = [];
  if (p.state !== "done")
    rare.push({
      label: "Group similar…",
      title: "Merge problems that differ only in words you pick.",
      run: onGroup,
    });
  if (p.group)
    rare.push({
      label: "Ungroup",
      title: ungroupTitle,
      run: () => void save(),
    });
  const back = p.state === "new" && p.doneAt;
  const line = p.line && printable(p.line);
  return (
    <li ref={item} className={marked ? "pb marked" : "pb"}>
      <div className="pb-line">
        <div className="pb-what">
          <div className="pb-who">
            <b>{p.app}</b>
            {p.hosts.length > 0 && (
              <span className="text-muted">on {p.hosts.join(", ")}</span>
            )}
            <Level of={p} />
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
          <p className="pb-msg">{line || <Template text={p.template} />}</p>
          {p.group && line && (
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
          <ViewLines of={p} />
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
          <More items={rare} disabled={busy} />
        </div>
      </div>
      {failed}
    </li>
  );
}

// GroupEntry is a group in the list of all groups: its rule, and the way to end
// it.
function GroupEntry(props: RowProps) {
  const { problem: p, data } = props;
  const { save, busy, failed } = useSave(props);
  return (
    <li className="gr">
      <div>
        <div className="pb-who">
          <b>{p.app}</b>
          <Level of={p} />
          <span className={p.state === "new" ? "tag tag-new" : "tag"}>
            {p.state}
          </span>
        </div>
        <p className="gr-rule">
          <Template text={p.template} />
        </p>
        <p className="pb-facts">
          {problemsText(p.members)}.
          {p.lastSeen ? (
            <>
              {" "}
              Last line <RelTime at={p.lastSeen} />.
            </>
          ) : (
            !data.incomplete && " No line in the last 7 days."
          )}
        </p>
      </div>
      <div className="pb-do">
        {(p.lastSeen || data.incomplete) && <ViewLines of={p} />}
        <button
          type="button"
          className="btn btn-s"
          title={ungroupTitle}
          disabled={busy}
          onClick={() => void save()}
        >
          Ungroup
        </button>
      </div>
      {failed}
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
  // Those that went into a group or were one that ended, since the answer in.
  const [changed, setChanged] = useState<{
    in: ProblemList;
    ids: Set<string>;
  }>();
  // The groups whose end is being saved.
  const [ending, setEnding] = useState<ReadonlySet<string>>(new Set());
  // Another answer may come while a change is saved: it does not know it either.
  const latest = useRef(answer);
  useLayoutEffect(() => {
    latest.current = answer;
  });
  const markChanged = (id: string) => {
    const now = latest.current!;
    setChanged((c) => ({
      in: now,
      ids: new Set(c?.in === now ? c.ids : []).add(id),
    }));
  };
  const heading = useRef<HTMLHeadingElement>(null);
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
  const rowProps = (p: Problem): RowProps => ({
    problem: p,
    data: answer!,
    stale,
    regrouped:
      ending.has(p.id) ||
      (stale && !!changed && changed.in === answer && changed.ids.has(p.id)),
    onUngroup: async () => {
      setEnding((ids) => new Set(ids).add(p.id));
      try {
        await ungroupProblem(p.id);
      } finally {
        setEnding((ids) => new Set([...ids].filter((id) => id !== p.id)));
      }
      setNotice(ungroupedNotice(p));
      markChanged(p.id);
      regrouped();
      // The clicked button waits and mostly goes with its row: the focus would
      // be lost. One that moved on meanwhile stays where it is.
      const at = document.activeElement;
      if (!at || at === document.body || at.matches(":disabled"))
        heading.current?.focus({ preventScroll: true });
    },
  });
  const row = (p: Problem) => (
    <Item
      key={p.id}
      {...rowProps(p)}
      marked={p.id === target}
      onDecided={(d) => {
        setNotice(decidedNotice(d));
        return decide(d, answer!);
      }}
      onGroup={() => setGrouping(p)}
    />
  );
  const names = new Set(
    data &&
      [data.new, data.known, data.noLevel, data.ignored, data.groups].flatMap(
        (list) => list.map((p) => p.app),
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
  // Not one of lists: a link to a group leads to its row, not to its rule.
  const groups = data ? of(data.groups) : [];
  const below =
    lists &&
    [lists.known, lists.noLevel, lists.ignored, groups].some(
      (list) => list.length > 0,
    );
  return (
    <section className="ov-problems" aria-label="Problems">
      <div className="ov-head">
        <div>
          <h1 className="ov-title" ref={heading} tabIndex={-1}>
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
      {lists && below && (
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
          <Group
            title="Groups"
            sub="Rules that merge similar problems. Ungroup one to split it again."
            count={groups.length}
            startOpen={false}
          >
            {groups.map((p) => (
              <GroupEntry key={p.id} {...rowProps(p)} />
            ))}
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
            markChanged(grouping.id);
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
