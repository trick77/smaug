// Problems: what the apps log at warn and error, each waiting for a decision,
// and below it what was decided before.
import {
  Fragment,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type KeyboardEvent,
  type MouseEvent,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";

import {
  setProblemState,
  ungroupProblem,
  type Problem,
  type ProblemList,
  type ProblemState,
} from "../api/client";
import { hold, useHold } from "../data";
import { lineParts } from "../lineParts";
import { toError, useSettled, type useLoad } from "../load";
import { printable } from "../printable";
import { problemsChanged, problemsOutdated } from "../problemCount";
import { applyDecision, settleProblems, showAll } from "../problems";
import { Link, logsUrl } from "../router";
import { rememberSize, sizeOf } from "../sizes";
import { sum } from "../stats";
import { Combobox } from "./Combobox";
import { ErrorNote } from "./ErrorNote";
import { Flash } from "./Flash";
import { GroupDialog, problemsText } from "./GroupDialog";
import { clockOf } from "./Histogram";
import { IconButton } from "./IconButton";
import { place } from "./place";
import { RelTime, spanSince, useNow } from "./RelTime";
import { Sparkline } from "./Sparkline";
import { Template } from "./Template";
import { groupedNotice, Toast, type Notice } from "./Toast";

// How many apps' new problems show at first.
const shownFirst = 5;
const slotMs = 30 * 60_000;
// A last line younger than this stands out.
const freshMs = 60 * 60_000;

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
// Sets the colours of a row's level for what is in it.
const toneClass = (p: Problem) => `tone-${toneOf(p.level) ?? "quiet"}`;
const levelText = (p: Problem) => p.level || "no level";

// Whether it is the plain left button, not one for a new tab or window.
const isPlain = (e: MouseEvent) =>
  e.button === 0 && !e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey;

// textWhilePressed makes a link plain text while the mouse button is down:
// Chrome and Safari begin no selection on a link. The click finds the link
// again; a drag of text marked before ends without a mouseup.
function textWhilePressed(e: MouseEvent<HTMLAnchorElement>) {
  if (!isPlain(e)) return;
  const link = e.currentTarget;
  const href = link.getAttribute("href");
  if (href === null) return;
  link.removeAttribute("href");
  const ends = ["mouseup", "dragend", "blur"];
  const restore = (end: Event) => {
    // Whatever had the focus loses it to the press.
    if (end.type === "blur" && end.target instanceof Element) return;
    link.setAttribute("href", href);
    ends.forEach((end) => window.removeEventListener(end, restore, true));
  };
  ends.forEach((end) => window.addEventListener(end, restore, true));
}

// LinesLink leads from what a problem logs to its lines.
function LinesLink({
  of: { id },
  children,
}: {
  of: Problem;
  children: ReactNode;
}) {
  const pressed = useRef({ x: 0, y: 0 });
  // Dragging over the text marks it, for copying: the click that ends it is
  // none. One on text marked before is: the browser unmarks it only afterwards.
  // The keyboard's has no detail.
  const onClick = (e: MouseEvent<HTMLAnchorElement>) => {
    const marked = window.getSelection();
    if (
      e.detail > 0 &&
      isPlain(e) &&
      Math.hypot(e.clientX - pressed.current.x, e.clientY - pressed.current.y) >
        3 &&
      marked &&
      !marked.isCollapsed &&
      e.currentTarget.contains(marked.anchorNode)
    )
      e.preventDefault();
  };
  return (
    <Link
      className="pb-lines"
      to={logsUrl({ field: `pattern=${id}`, range: "7d" })}
      title="View its lines in the logs"
      onMouseDown={(e) => {
        pressed.current = { x: e.clientX, y: e.clientY };
        textWhilePressed(e);
      }}
      onClick={onClick}
    >
      {children}
    </Link>
  );
}

// Message is the problem's newest line, tinted by what varies in it, or its
// template without one. A group's rule follows its line. A blank one says so:
// the link needs something to click.
function Message({ of: p }: { of: Problem }) {
  const text = p.line ? printable(p.line) : "";
  const line = text.trim() && text;
  const parts = useMemo(
    () => (line ? lineParts(line, p.template, p.cut) : undefined),
    [line, p.template, p.cut],
  );
  return (
    <>
      <LinesLink of={p}>
        <span className="pb-msg">
          {parts ? (
            parts.map(({ text, kind }, i) =>
              kind === "text" ? (
                text
              ) : (
                <span key={i} className={`ln-${kind}`}>
                  {text}
                </span>
              ),
            )
          ) : p.template.trim() ? (
            <Template text={p.template} />
          ) : (
            "(blank line)"
          )}
        </span>
      </LinesLink>
      {p.group && line && (
        <p className="pb-tpl">
          <Template text={p.template} />
        </p>
      )}
    </>
  );
}

// Gone stands over a row's buttons, which only keep their place then.
const Gone = () => <span className="gone-note">no longer listed</span>;

function Tags({ of: p }: { of: Problem }) {
  return (
    <>
      {p.state === "new" && p.doneAt && (
        <span className="tag tag-back">
          Back after {spanSince(p.doneAt, Date.parse(p.since))}
        </span>
      )}
      {p.state === "done" && <span className="tag">done</span>}
      {p.group && (
        <span className="tag">
          Group of {p.members.toLocaleString("en-US")}
        </span>
      )}
    </>
  );
}

function Facts({
  problem: p,
  uncounted,
  children,
}: {
  problem: Problem;
  // Its count says nothing.
  uncounted: boolean;
  // Stands before them.
  children?: ReactNode;
}) {
  const now = useNow();
  const trend = trendOf(p, now);
  const fresh = !!p.lastSeen && now - Date.parse(p.lastSeen) < freshMs;
  return (
    <p className="pb-facts">
      {children}
      For {spanSince(p.since, now)}
      {!uncounted &&
        (p.count === 0 ? (
          ", none in the last 24 h"
        ) : (
          <>
            ,{" "}
            <b>
              <Flash>
                {`${p.count.toLocaleString("en-US")} ${p.count === 1 ? "time" : "times"}`}
              </Flash>
            </b>{" "}
            in the last 24 h
          </>
        ))}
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
          <span className={fresh ? "fresh" : undefined}>
            Last <RelTime at={p.lastSeen} />.
          </span>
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

// decided is the decision a notice is about, none for a grouping.
type ProblemNotice = Notice & { decided?: Decided };

function decidedNotice(decided: Decided): ProblemNotice {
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

const ungroupedNotice = ({ id }: Problem): Notice => ({
  key: `${id} ungrouped`,
  text: "Ungrouped.",
});

// The decisions since an answer, oldest first, by the answer they lie over:
// they outlive the page's leaving, like the answer. Each is kept by itself, not
// the list it led to: one taken back leaves the others.
const taken = new WeakMap<ProblemList, Decided[]>();
const none: Decided[] = [];
let takenVersion = 0;
const takenListeners = new Set<() => void>();
const takenOver = (answer?: ProblemList) =>
  (answer && taken.get(answer)) ?? none;

function setTaken(over: ProblemList, list: Decided[]) {
  taken.set(over, list);
  takenVersion++;
  takenListeners.forEach((l) => l());
}

function subscribeTaken(onChange: () => void) {
  takenListeners.add(onChange);
  return () => {
    takenListeners.delete(onChange);
  };
}

const withDecisions = (list: ProblemList, decided: Decided[]) =>
  decided.reduce((l, d) => applyDecision(l, d.problem, d.to), list);
const noneGone: ReadonlySet<Problem> = new Set();

// useDecisions lays the decisions over the loaded problems, until other data
// comes. Where the browser cannot know where a row goes, it loads again.
export function useDecisions(loaded: ReturnType<typeof useLoad<ProblemList>>) {
  useSyncExternalStore(subscribeTaken, () => takenVersion);
  const { data: answer } = loaded;
  const list = takenOver(answer);
  const { shown, show } = useSettled(loaded, showAll, (before, next, of) =>
    // What was decided here is known to be gone from its list.
    settleProblems(
      { ...before, list: withDecisions(before.list, takenOver(of)) },
      next,
    ),
  );
  // What a decision is laid over is known only once the hub has saved it.
  const latest = useRef(loaded);
  useLayoutEffect(() => {
    latest.current = loaded;
  });
  const again = () => {
    problemsOutdated();
    latest.current.retry();
  };

  // decide answers whether its row waits for another answer. from is the answer
  // the row is from.
  const decide = (decided: Decided, from: ProblemList): boolean => {
    const { data, loading, reload } = latest.current;
    // One that came back gets another since, which only the hub knows. An
    // answer that came meanwhile may be from before the decision or after it.
    if (
      data !== from ||
      from.truncated ||
      from.uncounted ||
      decided.problem.state === "done" ||
      decided.problem.doneAt
    ) {
      again();
      return true;
    }
    problemsChanged();
    setTaken(from, [...takenOver(from), decided]);
    // So may the answer under way.
    if (loading) reload();
    return false;
  };
  const undo = (decided: Decided) => {
    const { data, loading, reload } = latest.current;
    const over = takenOver(data);
    if (!data || !over.includes(decided)) {
      again();
      return;
    }
    problemsChanged();
    setTaken(
      data,
      over.filter((d) => d !== decided),
    );
    if (loading) reload();
  };
  // regrouped loads again: only the hub knows a group's rows.
  const regrouped = again;
  const undecided = (rows: Problem[] = []) =>
    rows.filter((p) => !list.some((d) => d.problem.id === p.id));
  return {
    ...loaded,
    data: shown && withDecisions(shown.list, list),
    gone: shown?.gone ?? noneGone,
    waiting: undecided(shown?.waiting),
    others: undecided(shown?.others),
    lines: !!shown?.lines,
    // show lists the waiting ones and the others, and drops those that are
    // gone.
    show,
    // What the hub said last.
    answer,
    decide,
    undo,
    regrouped,
  };
}

type RowProps = {
  problem: Problem;
  // The hub's last answer, which a decision is laid over.
  data: ProblemList;
  // What is shown of it.
  list: ProblemList;
  stale: boolean;
  // It went into a group since data, or is one that ends or has ended, from
  // whichever of its rows: the buttons wait.
  regrouped: boolean;
  // The hub no longer has it in this list: it only keeps its place.
  gone: boolean;
  onUngroup: () => Promise<void>;
};

// useSave saves what a row's buttons do.
function useSave({
  problem: p,
  data,
  stale,
  regrouped,
  gone,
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
    const release = hold();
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
      release();
    }
  };
  return {
    save,
    busy: sending || regrouped || gone || (stale && changedIn === data),
    // Its Retry waits like the buttons. In a row that is gone it stays: the row
    // would shrink.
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

// More holds a row's rare actions. Its menu lies outside the panel, which would
// clip it.
function More({ items, disabled }: { items: MenuItem[]; disabled: boolean }) {
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  useHold(open);

  // The focus goes back first: a dialog that an item opens returns it to where
  // it was, and Tab goes on from there.
  const close = useCallback(() => {
    button.current?.focus({ preventScroll: true });
    setOpen(false);
  }, []);
  useLayoutEffect(() => {
    if (!open) return;
    place(menu.current!, button.current!.getBoundingClientRect(), {
      align: "right",
      gap: 6,
    });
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
        className="do-more"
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

const Level = ({ of }: { of: Problem }) => (
  <span className="pb-level">{levelText(of)}</span>
);

const Hosts = ({ names }: { names: string[] }) =>
  names.length > 0 && <span className="pb-hosts">on {names.join(", ")}</span>;

type ItemProps = Parameters<typeof useSave>[0] & {
  // The one a link asked for.
  marked: boolean;
  // Asks which words of it vary.
  onGroup: () => void;
};

// useItem is what a problem's row does, however it looks.
function useItem({ marked, onGroup, ...props }: ItemProps) {
  const { problem: p, gone } = props;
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
  return {
    item,
    failed,
    className: `${toneClass(p)}${marked ? " marked" : ""}${gone ? " gone" : ""}`,
    hits: (
      <Sparkline
        values={p.hits}
        tone={toneOf(p.level) ?? "muted"}
        label="Lines per 30 min, last 24 h"
      />
    ),
    actions: (
      <div className="pb-do">
        {actionsOf(p).map((action) => (
          <button
            key={action.to}
            type="button"
            title={action.title}
            disabled={busy}
            onClick={() => void save(action)}
          >
            {action.label}
          </button>
        ))}
        <More items={rare} disabled={busy} />
        {gone && <Gone />}
      </div>
    ),
  };
}

// Item is a problem in a list of all apps' problems.
function Item(props: ItemProps) {
  const { problem: p, list } = props;
  const { item, className, hits, actions, failed } = useItem(props);
  return (
    <li ref={item} className={`pb ${className}`}>
      <div className="pb-line">
        <div className="pb-what">
          <div className="pb-who">
            <b>{p.app}</b>
            <Hosts names={p.hosts} />
            <Level of={p} />
            <Tags of={p} />
          </div>
          <Message of={p} />
          <Facts problem={p} uncounted={list.uncounted} />
        </div>
        {hits}
        {actions}
      </div>
      {failed}
    </li>
  );
}

// Entry is a problem in its app's block, whose head names the app. Its level is
// a colour, and words for a screen reader.
function Entry({ hosts, ...props }: ItemProps & { hosts: string[] }) {
  const { problem: p, list } = props;
  const { item, className, hits, actions, failed } = useItem(props);
  return (
    <li ref={item} className={`en ${className}`}>
      <span className="sr-only">{levelText(p)}</span>
      <div className="en-main">
        <Message of={p} />
        <Facts problem={p} uncounted={list.uncounted}>
          <Tags of={p} />
          {hostsOf([p]).join() !== hosts.join() && <Hosts names={p.hosts} />}
        </Facts>
      </div>
      <div className="en-side">
        {hits}
        {actions}
      </div>
      {failed}
    </li>
  );
}

const hostsOf = (list: Problem[]) =>
  [...new Set(list.flatMap((p) => p.hosts))].sort();

// byApp bundles the problems by app: an app stands where its first one does,
// and its problems stay in order.
function byApp(list: Problem[]): Problem[][] {
  const blocks = new Map<string, Problem[]>();
  for (const p of list) {
    const block = blocks.get(p.app);
    if (block) block.push(p);
    else blocks.set(p.app, [p]);
  }
  return [...blocks.values()];
}

// Tally counts a block's problems by level.
function Tally({ of: list }: { of: Problem[] }) {
  const count = (level: Problem["level"]) =>
    list.filter((p) => p.level === level).length;
  const errors = count("error");
  const warns = count("warn");
  const other = list.length - errors - warns;
  const counts = [
    { n: errors, text: errors === 1 ? "error" : "errors", tone: "bad" },
    { n: warns, text: warns === 1 ? "warning" : "warnings", tone: "warn" },
    { n: other, text: "other", tone: "quiet" },
  ].filter(({ n }) => n > 0);
  return (
    <p className="blk-n">
      {counts.map(({ n, text, tone }, i) => (
        <Fragment key={tone}>
          {i > 0 && ", "}
          <span className={`tone-${tone}`}>
            {n.toLocaleString("en-US")} {text}
          </span>
        </Fragment>
      ))}
      {/* As high once all of them are gone. */}
      {counts.length === 0 && <>&nbsp;</>}
    </p>
  );
}

// Block is an app's new problems.
function Block({
  of: list,
  gone,
  entry,
}: {
  of: Problem[];
  gone: ReadonlySet<Problem>;
  entry: (p: Problem, hosts: string[]) => ReactNode;
}) {
  const hosts = hostsOf(list);
  return (
    <li className="blk">
      <div className="blk-head">
        <h2>{list[0].app}</h2>
        <Hosts names={hosts} />
        <Tally of={list.filter((p) => !gone.has(p))} />
      </div>
      <ul>{list.map((p) => entry(p, hosts))}</ul>
    </li>
  );
}

// GroupEntry is a group in the list of all groups: its rule, and the way to end
// it.
function GroupEntry(props: RowProps) {
  const { problem: p, list } = props;
  const { save, busy, failed } = useSave(props);
  const rule = (
    <span className="gr-rule">
      <Template text={p.template} />
    </span>
  );
  return (
    <li className={`gr ${toneClass(p)}${props.gone ? " gone" : ""}`}>
      <div>
        <div className="pb-who">
          <b>{p.app}</b>
          <Level of={p} />
          <span className={p.state === "new" ? "tag tag-new" : "tag"}>
            {p.state}
          </span>
        </div>
        {p.lastSeen || list.incomplete ? (
          <LinesLink of={p}>{rule}</LinesLink>
        ) : (
          rule
        )}
        <p className="pb-facts">
          {problemsText(p.members)}.
          {p.lastSeen ? (
            <>
              {" "}
              Last line <RelTime at={p.lastSeen} />.
            </>
          ) : (
            !list.incomplete && " No line in the last 7 days."
          )}
        </p>
      </div>
      <div className="pb-do">
        <button
          type="button"
          title={ungroupTitle}
          disabled={busy}
          onClick={() => void save()}
        >
          Ungroup
        </button>
        {props.gone && <Gone />}
      </div>
      {failed}
    </li>
  );
}

// Group is one of the closed lists; what is in it is drawn once it is open.
function Group({
  title,
  sub,
  rows,
  gone,
  startOpen,
  row,
}: {
  title: string;
  sub: string;
  rows: Problem[];
  gone: ReadonlySet<Problem>;
  startOpen: boolean;
  row: (p: Problem) => ReactNode;
}) {
  const [open, setOpen] = useState(startOpen);
  // Those gone before it was opened held no place anyone saw.
  const [skipped, setSkipped] = useState(gone);
  if (rows.length === 0) return null;
  return (
    <details
      open={open}
      onToggle={(e) => {
        const now = e.currentTarget.open;
        if (now && !open) setSkipped(gone);
        setOpen(now);
      }}
    >
      <summary>
        <b>
          {title} ({rows.filter((p) => !gone.has(p)).length})
        </b>
        <span>{sub}</span>
      </summary>
      {open && (
        <ul>{rows.filter((p) => !(skipped.has(p) && gone.has(p))).map(row)}</ul>
      )}
    </details>
  );
}

// The panels' heights at the very first visit: three apps' problems and three
// closed lists.
const defaults = { fresh: 380, below: 148 };
// One app's problems are another view than all of them.
const sizeNamesOf = (app: string) => ({
  fresh: app ? "app problems" : "problems",
  below: app ? "app lists" : "lists",
});

// ProblemsLoading stands in for the two panels, as high as they were last time.
function ProblemsLoading({ fresh, below }: { fresh: number; below: number }) {
  const entry = (width: number) => (
    <li key={width} className="en tone-quiet">
      <div className="en-main">
        <span className="sk-line">
          <span className="skeleton" style={{ width: `${width}%` }} />
        </span>
        <span className="sk-line">
          <span className="skeleton" style={{ width: "28%" }} />
        </span>
      </div>
    </li>
  );
  const widths = [
    [82, 46, 58],
    [70, 64],
    [88, 52],
  ];
  return (
    <>
      <p className="sr-only">Loading…</p>
      {fresh > 0 && (
        <div
          className="panel pb-fresh pb-loading"
          style={{ height: fresh }}
          aria-hidden="true"
        >
          <ul>
            {/* A block is over 90px high, whatever is too many is cut off. */}
            {Array.from({ length: Math.ceil(fresh / 90) }, (_, i) => (
              <li key={i} className="blk">
                <div className="blk-head">
                  <span className="sk-line">
                    <span className="skeleton" style={{ width: 90 }} />
                  </span>
                  <span className="sk-line">
                    <span className="skeleton" style={{ width: 60 }} />
                  </span>
                </div>
                <ul>{widths[i % widths.length].map(entry)}</ul>
              </li>
            ))}
          </ul>
        </div>
      )}
      {below > 0 && (
        <div
          className="panel pb-groups"
          style={{ height: below }}
          aria-hidden="true"
        />
      )}
    </>
  );
}

const headline = (n: number, app: string) =>
  `${n || "No"} new ${n === 1 ? "problem" : "problems"}${app ? ` in ${app}` : ""}`;

export function Problems({
  problems: {
    data,
    gone: goneRows,
    waiting,
    others,
    lines,
    show,
    answer,
    stale,
    error,
    recovered,
    hide,
    retry,
    decide,
    undo,
    regrouped,
  },
  app,
  asked,
  busy,
  at,
  late,
  more = false,
  onMore,
  onApp,
  onRefresh,
}: {
  problems: ReturnType<typeof useDecisions>;
  // The one shown, "" for all.
  app: string;
  // The id a link names, "" without one.
  asked: string;
  // Whether the user waits for any part of the page.
  busy: boolean;
  // When what the page shows is from, by this browser's clock.
  at?: number;
  // Why the last refresh that came by itself failed.
  late?: Error;
  // Whether the rest of the page has something waiting too, which onMore shows.
  more?: boolean;
  onMore?: () => void;
  onApp: (app: string) => void;
  // Loads the whole page again.
  onRefresh: () => void;
}) {
  // Whether all apps' new problems show, once that was chosen.
  const [choice, setChoice] = useState<boolean>();
  const [notice, setNotice] = useState<ProblemNotice>();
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
    list: data!,
    stale,
    gone: goneRows.has(p),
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
  const itemProps = (p: Problem): ItemProps => ({
    ...rowProps(p),
    marked: p.id === target,
    onDecided: (d) => {
      setNotice(decidedNotice(d));
      return decide(d, answer!);
    },
    onGroup: () => setGrouping(p),
  });
  const row = (p: Problem) => <Item key={p.id} {...itemProps(p)} />;
  const entry = (p: Problem, hosts: string[]) => (
    <Entry key={p.id} {...itemProps(p)} hosts={hosts} />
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
  const gone = answered && !single;
  const blocks = lists ? byApp(lists.fresh) : [];
  const freshCount = lists
    ? lists.fresh.filter((p) => !goneRows.has(p)).length
    : 0;
  const waitingCount = of(waiting).length;
  // What the button beside the title offers, "" without one.
  const offer =
    waitingCount > 0
      ? `+${waitingCount} new`
      : lines || more || of(others).length > 0
        ? "List changed"
        : "";
  const full = choice ?? blocks.slice(shownFirst).some(has);
  // Not one of lists: a link to a group leads to its row, not to its rule.
  const groups = data ? of(data.groups) : [];
  const below =
    lists &&
    [lists.known, lists.noLevel, lists.ignored, groups].some(
      (list) => list.length > 0,
    );
  const sizeNames = sizeNamesOf(app);
  const freshPanel = useRef<HTMLDivElement>(null);
  const belowPanel = useRef<HTMLDivElement>(null);
  // As they stand after a load: with nothing opened by hand.
  const untouched = !!lists && choice === undefined;
  useLayoutEffect(() => {
    if (!untouched) return;
    rememberSize(sizeNames.fresh, freshPanel.current?.offsetHeight ?? 0);
    if (!belowPanel.current?.querySelector("details[open]"))
      rememberSize(sizeNames.below, belowPanel.current?.offsetHeight ?? 0);
  });
  return (
    <section className="ov-problems" aria-label="Problems">
      <div className="ov-head">
        <div>
          <div className="ov-headline">
            <h1 className="ov-title" ref={heading} tabIndex={-1}>
              {lists ? headline(freshCount, app) : "Problems"}
            </h1>
            <span className="ov-offer" aria-live="polite">
              {offer && (
                <button
                  type="button"
                  className="more-new"
                  onClick={() => {
                    show();
                    onMore?.();
                    // The button goes with what it stood for.
                    heading.current?.focus({ preventScroll: true });
                  }}
                >
                  {offer}&ensp;·&ensp;Show
                </button>
              )}
            </span>
          </div>
          <p className="ov-sub">
            Errors and warnings your apps have not logged before, or that came
            back. Mark them done once fixed, or ignore them for good.
          </p>
        </div>
        <div className="ov-ctl">
          <Combobox
            label="App"
            value={app}
            all="All apps"
            options={[...names]
              .sort()
              .map((name) => ({ value: name, label: name }))}
            onChange={onApp}
          />
          <span
            className={late ? "asof late" : "asof"}
            title={
              late
                ? `The last refresh failed: ${late.message}`
                : "Refreshes every 30 s while this tab is in view"
            }
          >
            {at !== undefined && `Updated ${clockOf(new Date(at))}`}
            {late && <span className="sr-only">, the last refresh failed</span>}
          </span>
          <IconButton
            icon="refresh"
            label="Refresh"
            busy={busy}
            onClick={onRefresh}
          />
        </div>
      </div>
      {error && (
        <ErrorNote
          error={error}
          onRetry={retry}
          onHide={hide}
          stale={!!data}
          recovered={recovered}
          label="Could not load the problems"
        />
      )}
      {!lists && !error && (
        <ProblemsLoading
          fresh={sizeOf(sizeNames.fresh, defaults.fresh)}
          below={sizeOf(sizeNames.below, defaults.below)}
        />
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
      {lists && blocks.length > 0 && (
        <div className="panel pb-fresh" ref={freshPanel}>
          <ul>
            {(full ? blocks : blocks.slice(0, shownFirst)).map((list) => (
              <Block
                key={list[0].app}
                of={list}
                gone={goneRows}
                entry={entry}
              />
            ))}
          </ul>
          {blocks.length > shownFirst && (
            <button
              type="button"
              className="pb-all"
              onClick={() => setChoice(!full)}
            >
              {full ? "Show fewer" : `Show all ${freshCount}`}
            </button>
          )}
        </div>
      )}
      {lists && below && (
        // Another link opens another group.
        <div className="panel pb-groups" key={target} ref={belowPanel}>
          <Group
            title="Known, still going on"
            sub="You have seen these, and they are still logged."
            rows={lists.known}
            gone={goneRows}
            startOpen={has(lists.known)}
            row={row}
          />
          <Group
            title="Level unknown"
            sub="Smaug cannot tell whether these are errors."
            rows={lists.noLevel}
            gone={goneRows}
            startOpen={has(lists.noLevel)}
            row={row}
          />
          <Group
            title="Ignored"
            sub="No messages about these. Their lines stay in the logs."
            rows={lists.ignored}
            gone={goneRows}
            startOpen={has(lists.ignored)}
            row={row}
          />
          <Group
            title="Groups"
            sub="Rules that merge similar problems. Ungroup one to split it again."
            rows={groups}
            gone={goneRows}
            startOpen={false}
            row={(p) => <GroupEntry key={p.id} {...rowProps(p)} />}
          />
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
            setNotice(groupedNotice(result, grouping.group));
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
