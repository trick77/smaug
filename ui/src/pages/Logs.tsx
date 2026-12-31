// Logs: search the collected lines. The filters live in the URL; every change
// of them is a new search, nothing refetches by itself.
import {
  Fragment,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";

import {
  getLogFacets,
  getLogHistogram,
  getLogs,
  getProblem,
  type Level,
  type LogFacets,
  type LogHistogram,
  type LogLine,
  type LogQuery,
  type ProblemRef,
} from "../api/client";
import { Combobox } from "../components/Combobox";
import { Empty } from "../components/Empty";
import { ErrorNote } from "../components/ErrorNote";
import { GroupDialog } from "../components/GroupDialog";
import {
  clockOf,
  dateOf,
  dayOf,
  Histogram,
  pad,
  rangeText,
} from "../components/Histogram";
import { IconButton } from "../components/IconButton";
import { Template } from "../components/Template";
import { groupedNotice, Toast, type Notice } from "../components/Toast";
import { toError } from "../load";
import { printable } from "../printable";
import { problemsOutdated } from "../problemCount";
import { setQuery, usePageTitle, useQuery } from "../router";

const minute = 60_000;
export const defaultRange = "1h";
export const ranges = [
  { value: "15m", label: "Last 15 minutes", ms: 15 * minute },
  { value: "1h", label: "Last hour", ms: 60 * minute },
  { value: "24h", label: "Last 24 hours", ms: 24 * 60 * minute },
  { value: "7d", label: "Last 7 days", ms: 7 * 24 * 60 * minute },
];
const levels: { value: Level; label: string }[] = [
  { value: "error", label: "Error" },
  { value: "warn", label: "Warn and above" },
  { value: "info", label: "Info and above" },
  { value: "debug", label: "Debug and above" },
];
const streams = ["stdout", "stderr", "journal"];

// Filters is what the URL says. start and end are a fixed range, both "" when
// range counts back from now instead.
type Filters = Required<LogQuery> & { range: string };

const noFixedRange = { start: "", end: "" };

const noFilters: Omit<Filters, "range"> = {
  ...noFixedRange,
  q: "",
  app: "",
  ownapp: "",
  host: "",
  container: "",
  level: "",
  stream: "",
  fields: [],
  muted: false,
};

// The hub takes an app's timestamp up to 24 h ahead, and this browser's clock
// may be behind the hosts': a search ending now would miss the newest lines.
const endAhead = 24 * 60 * minute;

// The longest name plus value to filter by, in UTF-8 bytes. The hub refuses
// host, container and all fields above 3072 bytes together (maxExactBytes).
const maxFilterBytes = 1024;

// filterable: the hub refuses these names, see logdb.Filterable, and would
// split one with a "=" in the wrong place.
function filterable(name: string, value: string): boolean {
  return (
    !["", "_time", "_stream", "_stream_id"].includes(name) &&
    !name.endsWith("*") &&
    !name.includes("=") &&
    new TextEncoder().encode(name + value).length <= maxFilterBytes
  );
}

// cutField splits name=value at the first "=".
function cutField(field: string): [name: string, value: string] {
  const at = field.indexOf("=");
  return at < 0 ? ["", field] : [field.slice(0, at), field.slice(at + 1)];
}

// fixedRange is the time from start to end, none unless both are valid times
// in this order.
function fixedRange(start: string, end: string) {
  const [from, to] = [new Date(start), new Date(end)];
  return from < to
    ? { start: from.toISOString(), end: to.toISOString() }
    : noFixedRange;
}

// parseFilters reads the URL's query and ignores what it does not know.
function parseFilters(params: URLSearchParams): Filters {
  const get = (name: string) => params.get(name) ?? "";
  const stream = get("stream");
  return {
    q: get("q").trim(),
    range: ranges.find((r) => r.value === get("range"))?.value ?? defaultRange,
    ...fixedRange(get("start"), get("end")),
    app: get("app"),
    ownapp: get("ownapp"),
    host: get("host"),
    container: get("container"),
    level: levels.find((l) => l.value === get("level"))?.value ?? "",
    stream: streams.includes(stream) ? stream : "",
    fields: [...new Set(params.getAll("field"))].filter((f) =>
      filterable(...cutField(f)),
    ),
    muted: get("muted") === "hide",
  };
}

function showFilters({ fields, range, muted, ...single }: Filters) {
  const params = new URLSearchParams(single);
  if (range !== defaultRange) params.set("range", range);
  for (const f of fields) params.append("field", f);
  if (muted) params.set("muted", "hide");
  setQuery(params);
  // The new list starts at the top, wherever in the old one the click was.
  window.scrollTo(0, 0);
}

// toQueries is the search for the list and the one for the histogram, which
// ends now: a day ahead would leave its larger part empty.
function toQueries({ range, ...filters }: Filters): [LogQuery, LogQuery] {
  if (filters.start) return [filters, filters];
  const now = Date.now();
  const ms = ranges.find((r) => r.value === range)!.ms;
  const start = new Date(now - ms).toISOString();
  return [
    { ...filters, start, end: new Date(now + endAhead).toISOString() },
    { ...filters, start, end: new Date(now).toISOString() },
  ];
}

// The field that holds the id of a line's pattern.
const patternField = "pattern";

// Templates is the known patterns' templates by id.
type Templates = Record<string, string>;

// templateOf falls back to the id. It may come from the URL, so it may also be
// the name of something every object has.
function templateOf(templates: Templates, id: string): string {
  const known = Object.prototype.hasOwnProperty.call(templates, id);
  return known ? templates[id] : id;
}

const termsOf = (q: string) => q.split(/\s+/).filter(Boolean);

// Request is one search asked for; its identity tells it from any other.
type Request = { filters: Filters; tick: number };

// Result is the list on screen, from its first page on.
type Result = {
  request: Request;
  // Unique per answered search.
  run: number;
  // Sent unchanged with every page, so that all of them read the same range.
  query: LogQuery;
  lines: LogLine[];
  templates: Templates;
  next: string | null;
  // The line counts after which lines are missing.
  gaps: number[];
};

// Volume is the histogram on screen, without data when it could not be loaded.
type Volume = { request: Request; data?: LogHistogram };

type Failure = { request: Request; error: Error; older: boolean };

// useSearch runs a search whenever filters change and on reload. The previous
// result stays until the next one is there.
function useSearch(filters: Filters) {
  const [tick, setTick] = useState(0);
  const request = useMemo(() => ({ filters, tick }), [filters, tick]);
  const [result, setResult] = useState<Result>();
  const [failure, setFailure] = useState<Failure>();
  const [older, setOlder] = useState<Request>();
  const [volume, setVolume] = useState<Volume>();
  const [facets, setFacets] = useState<LogFacets>({
    apps: [],
    hosts: [],
    containers: [],
  });
  // The search whose answers still count; all others are dropped.
  const current = useRef(0);
  // The range and reload the facets were last asked for.
  const facetsOf = useRef("");

  useEffect(() => {
    const run = ++current.current;
    const live = () => current.current === run;
    const [query, volumeQuery] = toQueries(request.filters);
    const loadVolume = async () => {
      let data: LogHistogram | undefined;
      try {
        data = await getLogHistogram(volumeQuery);
      } catch {
        // The list is worth showing without it.
      }
      if (live()) setVolume({ request, data });
    };
    void loadVolume();
    getLogs(query).then(
      ({ lines, patterns: templates, next, truncated }) => {
        if (!live()) return;
        const gaps = truncated ? [lines.length] : [];
        setResult({ request, run, query, lines, templates, next, gaps });
        setFailure(undefined);
      },
      (err: unknown) => {
        if (live()) setFailure({ request, error: toError(err), older: false });
      },
    );
    // Finding the apps scans the whole range, and no other filter changes the
    // answer: ask only for another range or on reload.
    const { start, end } = request.filters;
    const range = `${start ? `${start} ${end}` : request.filters.range} ${request.tick}`;
    if (facetsOf.current === range) return;
    facetsOf.current = range;
    getLogFacets(query.start, query.end).then(
      (f) => {
        if (facetsOf.current === range)
          setFacets((old) => ({ ...f, apps: f.apps ?? old.apps }));
      },
      () => {
        // The selects keep their options; the next search asks again.
        if (facetsOf.current === range) facetsOf.current = "";
      },
    );
  }, [request]);

  const reload = useCallback(() => setTick((t) => t + 1), []);

  const loadOlder = () => {
    if (!result?.next) return;
    const run = current.current;
    const live = () => current.current === run;
    setOlder(request);
    setFailure(undefined);
    getLogs(result.query, result.next).then(
      (page) => {
        if (!live()) return;
        const lines = [...result.lines, ...page.lines];
        const gaps = page.truncated
          ? [...result.gaps, lines.length]
          : result.gaps;
        const templates = { ...result.templates, ...page.patterns };
        setResult({ ...result, lines, templates, next: page.next, gaps });
        setOlder(undefined);
      },
      (err: unknown) => {
        if (!live()) return;
        setFailure({ request, error: toError(err), older: true });
        setOlder(undefined);
      },
    );
  };

  // A failure of an earlier search is no news about this one.
  const failed = failure?.request === request ? failure : undefined;
  const fresh = result?.request === request;
  return {
    result,
    facets,
    volume,
    volumeStale: volume?.request !== request,
    // Whether result answers the current filters.
    fresh,
    loading: !fresh && !failed,
    loadingOlder: older === request,
    error: failed?.error,
    retry: failed?.older ? loadOlder : reload,
    reload,
    loadOlder,
  };
}

function Select({
  label,
  value,
  all,
  options,
  onChange,
}: {
  label: string;
  value: string;
  // The option for no filter; none when one is always chosen.
  all?: string;
  options: { value: string; label: string }[];
  onChange: (value: string) => void;
}) {
  return (
    <label className="field">
      <span className="field-l">{label}</span>
      <select
        className={value ? "ctl on" : "ctl"}
        value={value}
        onChange={(e) => onChange(e.target.value)}
      >
        {all && <option value="">{all}</option>}
        {options.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </select>
    </label>
  );
}

// Names is a filter whose names are many: one types to find one.
function Names(props: Parameters<typeof Combobox>[0]) {
  return (
    <label className="field">
      <span className="field-l">{props.label}</span>
      <Combobox {...props} />
    </label>
  );
}

// named lists names as options, the selected one too when it did not log in
// the range.
function named(names: string[], selected: string) {
  const all =
    selected && !names.includes(selected) ? [...names, selected].sort() : names;
  return all.map((n) => ({ value: n, label: n }));
}

// looseApp stands in the App select for the filter app, which only a link sets.
// No app has a name like it.
const looseApp = "\0";

function appOptions(names: string[], { app, ownapp }: Filters) {
  const apps = named(names, ownapp);
  return app && !ownapp
    ? [{ value: looseApp, label: `${app} (app or container)` }, ...apps]
    : apps;
}

function FilterBar({
  filters,
  facets,
  templates,
  busy,
  onReload,
}: {
  filters: Filters;
  facets: LogFacets;
  templates: Templates;
  busy: boolean;
  onReload: () => void;
}) {
  // What is typed but not yet searched for, dropped when the URL's search
  // changes.
  const [draft, setDraft] = useState({ q: filters.q, text: filters.q });
  if (draft.q !== filters.q) setDraft({ q: filters.q, text: filters.q });

  const set = (change: Partial<Filters>) =>
    showFilters({ ...filters, ...change });
  const search = () => {
    const q = draft.text.trim();
    if (q === filters.q) onReload();
    else set({ q });
  };
  return (
    <form
      className="panel"
      role="search"
      onSubmit={(e) => {
        e.preventDefault();
        search();
      }}
    >
      <div className="filters">
        <label className="field field-search">
          <span className="field-l">Search</span>
          <input
            type="search"
            className={draft.text ? "ctl on" : "ctl"}
            placeholder="Search whole words"
            value={draft.text}
            onChange={(e) => {
              const text = e.target.value;
              setDraft({ q: filters.q, text });
              // Emptied, by its × or by key, it searches at once: nobody presses
              // Enter in an empty field.
              if (!text && filters.q) set({ q: "" });
            }}
          />
        </label>
        <Select
          label="Time range"
          // Not the preset under a fixed range: a select reports no choice of
          // what it shows already.
          value={filters.start ? "" : filters.range}
          all={filters.start && "Fixed range"}
          options={ranges}
          onChange={(range) => set({ range, ...noFixedRange })}
        />
        <Names
          label="App"
          value={filters.ownapp || (filters.app && looseApp)}
          all="All apps"
          options={appOptions(facets.apps ?? [], filters)}
          onChange={(ownapp) => ownapp !== looseApp && set({ ownapp, app: "" })}
        />
        <Names
          label="Host"
          value={filters.host}
          all="All hosts"
          options={named(facets.hosts, filters.host)}
          onChange={(host) => set({ host })}
        />
        <Names
          label="Container"
          value={filters.container}
          all="All containers"
          options={named(facets.containers, filters.container)}
          onChange={(container) => set({ container })}
        />
        <Select
          label="Level"
          value={filters.level}
          all="All levels"
          options={levels}
          onChange={(level) => set({ level: level as Level | "" })}
        />
        <Select
          label="Stream"
          value={filters.stream}
          all="All streams"
          options={named(streams, filters.stream)}
          onChange={(stream) => set({ stream })}
        />
        {/* For Enter: a form with several text fields is not sent without a
            submit button. Not Refresh: disabled, it would block Enter. */}
        <button type="submit" hidden />
        <IconButton
          icon="refresh"
          label="Refresh"
          busy={busy}
          disabled={busy}
          onClick={search}
        />
        <label className="toggle">
          <input
            type="checkbox"
            role="switch"
            checked={filters.muted}
            onChange={(e) => set({ muted: e.target.checked })}
          />
          Hide ignored problems
        </label>
      </div>
      <Chips filters={filters} templates={templates} set={set} />
    </form>
  );
}

function Chips({
  filters,
  templates,
  set,
}: {
  filters: Filters;
  templates: Templates;
  set: (change: Partial<Filters>) => void;
}) {
  const { start, end, q, app, ownapp, host, container, level, stream, fields } =
    filters;
  const all: {
    name: string;
    value: string;
    without: Partial<Filters>;
    // Tells apart what reads the same: two patterns may share a template.
    key?: string;
  }[] = [
    {
      name: "time",
      value: start && rangeText(new Date(start), new Date(end)),
      without: noFixedRange,
    },
    { name: "contains", value: q, without: { q: "" } },
    { name: "app", value: ownapp, without: { ownapp: "" } },
    { name: "app or container", value: app, without: { app: "" } },
    { name: "host", value: host, without: { host: "" } },
    { name: "container", value: container, without: { container: "" } },
    {
      name: "level",
      value: levels.find((l) => l.value === level)?.label.toLowerCase() ?? "",
      without: { level: "" },
    },
    { name: "stream", value: stream, without: { stream: "" } },
    ...fields.map((f) => {
      const [name, value] = cutField(f);
      const shown =
        name === patternField ? templateOf(templates, value) : value;
      return {
        name: "",
        value: `${name} = ${shown}`,
        without: { fields: fields.filter((other) => other !== f) },
        key: f,
      };
    }),
  ];
  const chips = all.filter((c) => c.value);
  if (chips.length === 0) return null;
  return (
    <div className="active" role="group" aria-label="Active filters">
      <span>Filtered by</span>
      {chips.map(({ name, value, without, key = value }) => (
        <span className="chip" key={`${name} ${key}`}>
          <span>
            {name && <span className="chip-name">{name} </span>}
            <code>{value}</code>
          </span>
          <button
            type="button"
            className="chip-x"
            aria-label={`Remove filter ${name && `${name} `}${value}`}
            onClick={() => set(without)}
          >
            ×
          </button>
        </span>
      ))}
      <button type="button" className="clear" onClick={() => set(noFilters)}>
        Clear all
      </button>
    </div>
  );
}

// wordRanges finds term in text as the hub's search does: in any case, and not
// inside a longer word.
function wordRanges(text: string, term: string): [number, number][] {
  const word = "[\\p{L}\\p{N}_]";
  const isWord = new RegExp(word, "u");
  const chars = [...term];
  const pattern =
    (isWord.test(chars[0]) ? `(?<!${word})` : "") +
    term.replace(/[\\^$.*+?()[\]{}|/]/g, "\\$&") +
    (isWord.test(chars[chars.length - 1]) ? `(?!${word})` : "");
  return [...text.matchAll(new RegExp(pattern, "giu"))].map((m) => [
    m.index,
    m.index + m[0].length,
  ]);
}

function Highlight({ text, terms }: { text: string; terms: string[] }) {
  const found = terms
    .flatMap((t) => wordRanges(text, t))
    .sort(([a], [b]) => a - b);
  const out: ReactNode[] = [];
  let at = 0;
  for (let i = 0; i < found.length;) {
    const start = found[i][0];
    let end = found[i][1];
    // Terms may overlap ("i/o" and "o"): one mark over all of them.
    for (i++; i < found.length && found[i][0] < end; i++)
      end = Math.max(end, found[i][1]);
    out.push(
      text.slice(at, start),
      <mark key={start}>{text.slice(start, end)}</mark>,
    );
    at = end;
  }
  return (
    <>
      {out}
      {text.slice(at)}
    </>
  );
}

// The browser's Date keeps milliseconds of the line's time.
const exactClockOf = (d: Date) =>
  `${clockOf(d)}.${pad(d.getMilliseconds(), 3)}`;

// spanOf is the time lines cover, oldest first.
function spanOf(lines: LogLine[]) {
  const from = new Date(lines[lines.length - 1].time);
  const to = new Date(lines[0].time);
  const oneDay = dateOf(from) === dateOf(to);
  return {
    oneDay,
    text:
      `${dateOf(from)}, ${clockOf(from)} – ` +
      `${oneDay ? "" : `${dateOf(to)}, `}${clockOf(to)}`,
  };
}

type AddFilter = (name: string, value: string) => void;

function Row({
  line,
  terms,
  templates,
  dated,
  onFilter,
  onGroup,
}: {
  line: LogLine;
  templates: Templates;
  terms: string[];
  // Say the day too.
  dated: boolean;
  onFilter: AddFilter;
  onGroup: (problem: ProblemRef) => void;
}) {
  const [open, setOpen] = useState(false);
  const { level, fields } = line;
  const time = new Date(line.time);
  const message = <Highlight text={printable(line.msg)} terms={terms} />;
  return (
    <li className={level ? `row lv-${level}` : "row"}>
      <button
        type="button"
        className="line"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        <time className="r-time" dateTime={line.time}>
          {dated && `${dayOf(time)} `}
          {exactClockOf(time)}
        </time>
        <span className="r-level">{level}</span>
        <span className="r-host">{fields.host}</span>
        <span className="r-ctr">{fields.container}</span>
        <span className="r-msg">
          {fields.stream === "stderr" && <span className="tag">stderr</span>}
          {message}
        </span>
      </button>
      {open && (
        <Detail
          fields={fields}
          message={message}
          templates={templates}
          onFilter={onFilter}
          onGroup={onGroup}
        />
      )}
    </li>
  );
}

function Detail({
  fields,
  message,
  templates,
  onFilter,
  onGroup,
}: {
  fields: LogLine["fields"];
  message: ReactNode;
  templates: Templates;
  onFilter: AddFilter;
  onGroup: (problem: ProblemRef) => void;
}) {
  const similar = useRef<HTMLButtonElement>(null);
  const [looking, setLooking] = useState(false);
  // Why there is no dialog: a failure, lines that cannot be grouped, or a done
  // problem. A group takes its decision over: new ones would be done unseen.
  const [refusal, setRefusal] = useState<
    Error | "nothing in common" | "done"
  >();
  // The answer for a closed row, or one of an earlier search, is dropped.
  const live = useRef(false);
  useEffect(() => {
    live.current = true;
    return () => {
      live.current = false;
    };
  }, []);
  // Disabled, the button lost the focus. It has it again before the dialog
  // opens, which gives it back there. Not when the row opens: live is false
  // then.
  useLayoutEffect(() => {
    if (!looking && live.current && document.activeElement === document.body)
      similar.current?.focus({ preventScroll: true });
  }, [looking]);

  const group = async () => {
    setLooking(true);
    setRefusal(undefined);
    try {
      const problem = await getProblem(fields[patternField]);
      if (!live.current) return;
      if (!problem.groupable) setRefusal("nothing in common");
      else if (problem.state === "done") setRefusal("done");
      else onGroup(problem);
    } catch (err) {
      if (live.current) setRefusal(toError(err));
    }
    if (live.current) setLooking(false);
  };
  return (
    <div className="detail">
      <p className="full">{message}</p>
      <dl className="fields">
        {Object.keys(fields)
          .sort()
          .map((name) => (
            <Fragment key={name}>
              <dt>{name}</dt>
              <dd>
                <span>
                  {name === patternField ? (
                    <Template text={templateOf(templates, fields[name])} />
                  ) : (
                    fields[name]
                  )}
                </span>
                {filterable(name, fields[name]) && (
                  <button
                    type="button"
                    className="fadd"
                    title="Filter by this value"
                    aria-label={`Filter by ${name}`}
                    onClick={() => onFilter(name, fields[name])}
                  >
                    +
                  </button>
                )}
                {name === patternField && (
                  <button
                    ref={similar}
                    type="button"
                    className="act"
                    title="Merge problems that differ only in words you pick."
                    disabled={looking}
                    onClick={() => void group()}
                  >
                    Group similar…
                  </button>
                )}
              </dd>
            </Fragment>
          ))}
      </dl>
      {refusal instanceof Error ? (
        <p className="gd-error" role="alert">
          {refusal.message}
        </p>
      ) : (
        refusal && (
          <p className="gd-help" role="status">
            {refusal === "done"
              ? "This problem is done. Grouping would mark the similar ones done too: decide on it on the Overview first."
              : "These lines have nothing in common: this app logs more different messages than Smaug tells apart."}
          </p>
        )
      )}
    </div>
  );
}

function LineList({
  result,
  dated,
  stale,
  busy,
  onFilter,
  onGroup,
  onOlder,
}: {
  result: Result;
  dated: boolean;
  // The next search is running, this is still the previous one's list.
  stale: boolean;
  busy: boolean;
  onFilter: AddFilter;
  onGroup: (problem: ProblemRef) => void;
  onOlder: () => void;
}) {
  const terms = termsOf(result.query.q);
  return (
    <div className={dated ? "panel lines dated" : "panel lines"}>
      <ListHead />
      {/* A new search starts with every row closed. */}
      <ul
        key={result.run}
        className={stale ? "stale" : undefined}
        aria-busy={stale}
      >
        {result.lines.map((line, i) => (
          <Fragment key={i}>
            <Row
              line={line}
              terms={terms}
              templates={result.templates}
              dated={dated}
              onFilter={onFilter}
              onGroup={onGroup}
            />
            {result.gaps.includes(i + 1) && (
              <li className="more-note">
                More lines share this timestamp than can be shown.
              </li>
            )}
          </Fragment>
        ))}
      </ul>
      {result.next && (
        <div className="older">
          <button
            type="button"
            className="btn"
            disabled={busy}
            onClick={onOlder}
          >
            Load older
          </button>
        </div>
      )}
    </div>
  );
}

function ListHead() {
  return (
    <div className="lhead" aria-hidden="true">
      <span>Time</span>
      <span>Level</span>
      <span>Host</span>
      <span>Container</span>
      <span>Message</span>
    </div>
  );
}

// ListLoading stands in while there is no list to keep on screen.
function ListLoading() {
  return (
    <>
      <p className="result">Loading…</p>
      <div className="panel lines" aria-hidden="true">
        <ListHead />
        {Array.from({ length: 6 }, (_, i) => (
          <div key={i} className="row line">
            {Array.from({ length: 5 }, (_, c) => (
              <span key={c} className="skeleton" />
            ))}
          </div>
        ))}
      </div>
    </>
  );
}

// VolumePanel is how the search's lines spread over its range. The previous
// histogram stays until the next one is there, the panel's height from the
// start.
function VolumePanel({
  volume,
  stale,
  onSelect,
}: {
  volume?: Volume;
  stale: boolean;
  onSelect: (start: string, end: string) => void;
}) {
  if (volume && !volume.data)
    return (
      <p className="panel mt-4 empty">The histogram could not be loaded.</p>
    );
  return (
    <section
      className={volume && stale ? "panel hist mt-4 stale" : "panel hist mt-4"}
      aria-label="Volume"
      aria-busy={stale}
    >
      {volume?.data && (
        <Histogram
          buckets={volume.data.buckets}
          stepSeconds={volume.data.stepSeconds}
          onSelect={onSelect}
        />
      )}
    </section>
  );
}

export function LogsPage() {
  usePageTitle("Logs");
  const params = useQuery();
  const filters = useMemo(() => parseFilters(params), [params]);
  const search = useSearch(filters);
  const { result, error, loading, loadingOlder } = search;
  const lines = result?.lines ?? [];
  const span = lines.length > 0 ? spanOf(lines) : undefined;
  // The problem whose words are being picked.
  const [grouping, setGrouping] = useState<ProblemRef>();
  const [notice, setNotice] = useState<Notice>();
  // The same function every time: a new one would start the ten seconds again.
  const closeToast = useCallback(() => setNotice(undefined), []);

  const addFilter: AddFilter = (name, value) => {
    if (
      name === "host" ||
      name === "container" ||
      (name === "stream" && streams.includes(value))
    ) {
      showFilters({ ...filters, [name]: value });
      return;
    }
    const field = `${name}=${value}`;
    if (!filters.fields.includes(field))
      showFilters({ ...filters, fields: [...filters.fields, field] });
  };

  return (
    <>
      <h1 className="sr-only">Logs</h1>
      <FilterBar
        filters={filters}
        facets={search.facets}
        templates={result?.templates ?? {}}
        busy={loading || loadingOlder}
        onReload={search.reload}
      />
      <VolumePanel
        volume={search.volume}
        stale={search.volumeStale}
        onSelect={(start, end) => showFilters({ ...filters, start, end })}
      />
      {error && (
        <div className="mt-4">
          <ErrorNote error={error} onRetry={search.retry} stale={!!span} />
        </div>
      )}
      {!span && loading && <ListLoading />}
      {result && span && (
        <>
          <p className="result">
            <span role="status">
              {loading ? (
                "Loading…"
              ) : (
                <>
                  <b>
                    {lines.length} {lines.length === 1 ? "line" : "lines"}
                  </b>
                  &ensp;·&ensp;newest first
                </>
              )}
            </span>
            {!loading && <span>{span.text}</span>}
          </p>
          <LineList
            result={result}
            dated={!span.oneDay}
            stale={loading}
            busy={!search.fresh || loadingOlder}
            onFilter={addFilter}
            // Another row's late answer does not replace an open dialog.
            onGroup={(p) => setGrouping((open) => open ?? p)}
            onOlder={search.loadOlder}
          />
        </>
      )}
      {!span && search.fresh && (
        <div className="panel mt-4">
          <Empty>
            <b>No lines match</b>
            Widen the time range or drop a filter.
          </Empty>
        </div>
      )}
      {/* The list stays as it is: a stored line keeps its own pattern. */}
      {grouping && (
        <GroupDialog
          key={grouping.id}
          problem={grouping}
          onGrouped={(grouped) => {
            // Closed while it was saved, another one may be open by now.
            setGrouping((open) => (open === grouping ? undefined : open));
            setNotice(groupedNotice(grouped, grouping.group));
            problemsOutdated();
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
            problemsOutdated();
          }}
          onClose={closeToast}
        />
      )}
    </>
  );
}
