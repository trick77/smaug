// Hosts: every enrolled host on one line, whether its agent still reports and
// how fresh its containers' logs are. A host opens to list the containers: the
// ones that need a look first, then all of them by project.
import {
  useCallback,
  useId,
  useRef,
  useState,
  type CSSProperties,
  type MouseEvent,
} from "react";

import {
  getHosts,
  setHostIntermittent,
  type Container,
  type Host,
} from "../api/client";
import { Cell } from "../components/Cell";
import { Dot } from "../components/Dot";
import { Empty, SkeletonRows } from "../components/Empty";
import { ErrorNote } from "../components/ErrorNote";
import { OffMark } from "../components/OffMark";
import {
  formatDateTime,
  relative,
  relativeShort,
  RelTime,
  useNow,
} from "../components/RelTime";
import { useApi } from "../data";
import {
  ageClass,
  groupContainers,
  isQuiet,
  logsRange,
  lookOrder,
  needsLook,
  stripOrder,
  type AgeClass,
  type Group,
  type Sort,
} from "../hosts";
import { toError } from "../load";
import { Link, logsUrl, setQuery, usePageTitle, useQuery } from "../router";

const states = {
  ok: { tone: "ok", text: "reporting", className: "" },
  stale: { tone: "warn", text: "silent", className: "warn-t" },
  never: { tone: undefined, text: "never reported", className: "text-faint" },
} as const;

type Show = "all" | "needs" | "quiet";

// View is what the user set in an open host.
type View = { filter: string; show: Show; sort: Sort };

const defaultView: View = { filter: "", show: "all", sort: "name" };

const sorts: Option<Sort>[] = [
  { value: "name", label: "Name" },
  { value: "last", label: "Last log" },
];

const legend: { tick: AgeClass; text: string }[] = [
  { tick: "fresh", text: "fresh" },
  { tick: "hour", text: "under an hour" },
  { tick: "day", text: "under a day" },
  { tick: "old", text: "older" },
  { tick: "never", text: "no logs yet" },
  { tick: "unreadable", text: "unreadable" },
  { tick: "excluded", text: "excluded" },
];

// The host's detail stands under these.
const columns = 6;

const keyOf = (c: Container) => `${c.runtime}/${c.name}/${c.id}`;

function tickTitle(c: Container, now: number): string {
  switch (ageClass(c, now)) {
    case "excluded":
      return `${c.name}, excluded`;
    case "unreadable":
      return `${c.name}, ${c.error}`;
    case "never":
      return `${c.name}, no logs yet`;
    default:
      return `${c.name}, last log ${relative(c.lastLog!, now)}`;
  }
}

// ContainerSummary is the host's containers on one line: how many, a tick for
// each, and in words what is wrong. The ticks' other classes are words for
// screen readers only.
function ContainerSummary({
  containers,
  now,
}: {
  containers: Container[];
  now: number;
}) {
  const count = (...classes: AgeClass[]) =>
    containers.filter((c) => classes.includes(ageClass(c, now))).length;
  const unreadable = count("unreadable");
  const never = count("never");
  const unshown = [
    [count("fresh", "hour", "day"), "logging"] as const,
    [count("old"), "quiet over 24 h"] as const,
    [count("excluded"), "excluded"] as const,
  ].filter(([n]) => n > 0);
  return (
    <div className="ccell">
      <span className="cmain">
        <span className="cnum">{containers.length}</span>
        {containers.length > 0 && (
          <span
            className="strip"
            aria-hidden="true"
            style={{ "--n": containers.length } as CSSProperties}
          >
            {stripOrder(containers, now).map((c) => (
              <span
                key={keyOf(c)}
                className={`tick ${ageClass(c, now)}`}
                title={tickTitle(c, now)}
              />
            ))}
          </span>
        )}
      </span>
      {unshown.length > 0 && (
        <span className="sr-only">
          {unshown.map(([n, text]) => `${n} ${text}`).join(", ")}
        </span>
      )}
      {unreadable + never > 0 && (
        <span className="cnotes">
          {unreadable > 0 && (
            <span className="warn-t">{unreadable} unreadable</span>
          )}
          {unreadable > 0 && never > 0 && ", "}
          {never > 0 && <span>{never} no logs yet</span>}
        </span>
      )}
    </div>
  );
}

type Option<T> = { value: T; label: string; count?: number };

function Segmented<T extends string>({
  name,
  label,
  options,
  value,
  onChange,
}: {
  name: string;
  label: string;
  options: Option<T>[];
  value: T;
  onChange: (value: T) => void;
}) {
  return (
    <div className="seg" role="radiogroup" aria-label={label}>
      {options.map((o) => (
        <label key={o.value}>
          <input
            type="radio"
            name={name}
            value={o.value}
            checked={o.value === value}
            onChange={() => onChange(o.value)}
          />
          {o.label}
          {o.count !== undefined && (
            <>
              {" "}
              <span className="segn">{o.count}</span>
            </>
          )}
        </label>
      ))}
    </div>
  );
}

// ContainerLink leads to the container's lines, over a range that holds the
// last one. A project the name begins with is muted.
function ContainerLink({
  host,
  c,
  project = "",
  now,
}: {
  host: string;
  c: Container;
  project?: string;
  now: number;
}) {
  const prefix =
    project !== "" && c.name.startsWith(`${project}-`) ? `${project}-` : "";
  return (
    <Link
      className="cn"
      title={c.name}
      to={logsUrl({
        host,
        container: c.name,
        range: logsRange(c.lastLog, now),
      })}
    >
      {prefix && <span className="pre">{prefix}</span>}
      {c.name.slice(prefix.length)}
    </Link>
  );
}

function ContainerAge({ c, now }: { c: Container; now: number }) {
  const age = ageClass(c, now);
  const className = `ca ${age}`;
  switch (age) {
    case "excluded":
      return <span className={className}>excluded</span>;
    case "unreadable":
      return (
        <span className={className} title={c.error}>
          unreadable
        </span>
      );
    case "never":
      return <span className={className}>no logs yet</span>;
    default:
      return (
        <time
          className={className}
          dateTime={c.lastLog!}
          title={formatDateTime(c.lastLog!)}
        >
          {relativeShort(c.lastLog!, now)}
        </time>
      );
  }
}

// groupText counts a group's containers, out of all when some are left out.
function groupText(group: Group, shown: number, now: number): string {
  const total = group.containers.length;
  const count = shown === total ? `${total}` : `${shown} of ${total}`;
  const newest = group.newest
    ? `, newest ${relativeShort(group.newest, now)}`
    : "";
  return `${count} container${total === 1 ? "" : "s"}${newest}`;
}

function NeedsLook({
  host,
  containers,
  now,
}: {
  host: string;
  containers: Container[];
  now: number;
}) {
  return (
    <section className="needs">
      <h2 className="gh">
        <span className="gn">Needs a look</span>
      </h2>
      <ul>
        {containers.map((c) => (
          <li key={keyOf(c)} className="nl">
            <ContainerLink host={host} c={c} now={now} />
            {c.error ? (
              <span className="warn-t">{c.error}</span>
            ) : (
              <span>no logs yet</span>
            )}
          </li>
        ))}
      </ul>
    </section>
  );
}

const inShow: Record<Show, (c: Container, now: number) => boolean> = {
  all: () => true,
  needs: needsLook,
  quiet: isQuiet,
};

function ContainerList({ h, view, now }: { h: Host; view: View; now: number }) {
  const filter = view.filter.trim();
  const matches = (c: Container) =>
    c.name.toLowerCase().includes(filter.toLowerCase());
  const shows = (c: Container) => inShow[view.show](c, now);

  // Grouped before it is filtered: a group keeps its name and its total.
  const groups = groupContainers(h.containers, view.sort, now)
    .map((group) => ({
      group,
      shown: group.containers.filter((c) => shows(c) && matches(c)),
    }))
    .filter(({ shown }) => shown.length > 0);

  if (groups.length === 0) {
    // The filter text is to blame only where the switch leaves something.
    let why = `No container matches “${filter}”.`;
    if (!h.containers.some(shows)) {
      why =
        view.show === "needs"
          ? "No container needs a look."
          : "No container has been quiet for over 24 h.";
    }
    return <p className="dempty">{why}</p>;
  }

  const look =
    view.show === "quiet" ? [] : lookOrder(h.containers.filter(matches), now);
  return (
    <>
      {look.length > 0 && (
        <NeedsLook host={h.name} containers={look} now={now} />
      )}
      <div className="groups">
        {groups.map(({ group, shown }) => (
          <section key={group.project} className="grp">
            <h2 className="gh">
              <span className="gn">{group.project || "Other"}</span>{" "}
              <span className="gm">{groupText(group, shown.length, now)}</span>
            </h2>
            <ul>
              {shown.map((c) => (
                <li key={keyOf(c)} className={c.excluded ? "cl excl" : "cl"}>
                  <ContainerLink
                    host={h.name}
                    c={c}
                    project={group.project}
                    now={now}
                  />
                  <ContainerAge c={c} now={now} />
                </li>
              ))}
            </ul>
          </section>
        ))}
      </div>
    </>
  );
}

function HostDetail({
  id,
  h,
  view,
  onView,
  now,
}: {
  id: string;
  h: Host;
  view: View;
  onView: (view: View) => void;
  now: number;
}) {
  const count = (show: Show) =>
    h.containers.filter((c) => inShow[show](c, now)).length;
  return (
    <tr className="drow" id={id}>
      <Cell colSpan={columns}>
        <div className="dtools">
          <input
            type="search"
            className={view.filter.trim() ? "ctl on" : "ctl"}
            placeholder="Filter containers"
            aria-label={`Filter the containers of ${h.name}`}
            autoComplete="off"
            spellCheck={false}
            value={view.filter}
            onChange={(e) => onView({ ...view, filter: e.target.value })}
          />
          <Segmented
            name={`${id}-show`}
            label="Show"
            options={[
              { value: "all", label: "All", count: count("all") },
              { value: "needs", label: "Needs a look", count: count("needs") },
              {
                value: "quiet",
                label: "Quiet over 24 h",
                count: count("quiet"),
              },
            ]}
            value={view.show}
            onChange={(show) => onView({ ...view, show })}
          />
          <div className="sortgrp">
            <span aria-hidden="true">Sort</span>
            <Segmented
              name={`${id}-sort`}
              label="Sort"
              options={sorts}
              value={view.sort}
              onChange={(sort) => onView({ ...view, sort })}
            />
          </div>
        </div>
        <p className="dhint">The time beside a container is its last log.</p>
        <ContainerList h={h} view={view} now={now} />
      </Cell>
    </tr>
  );
}

function HostRow({
  h,
  open,
  onToggle,
  view,
  onView,
  saving,
  onIntermittent,
  now,
}: {
  h: Host;
  open: boolean;
  onToggle: () => void;
  view: View;
  onView: (view: View) => void;
  // The "Not always on" that h does not have yet.
  saving: boolean | undefined;
  onIntermittent: (on: boolean) => void;
  now: number;
}) {
  const detail = useId();
  const state = states[h.state];
  const off = h.intermittent && h.state === "stale";
  const canOpen = h.containers.length > 0;
  const name = (
    <span className={off ? "hname text-muted" : "hname"} title={h.name}>
      {h.name}
    </span>
  );

  // A click that ends a text selection is not one on the row; the button has no
  // text to select. The checkbox has a click of its own.
  function onRowClick(e: MouseEvent) {
    const target = e.target as Element;
    if (target.closest("label, input")) return;
    const onButton = target.closest("button") !== null;
    const selection = window.getSelection();
    if (!onButton && selection && !selection.isCollapsed) return;
    onToggle();
  }

  return (
    <>
      {/* The whole row opens the host; the button in it, whose click arrives
          here too, is for the keyboard and screen readers. */}
      <tr
        className={`hrow${canOpen ? " can" : ""}${open ? " open" : ""}`}
        onClick={canOpen ? onRowClick : undefined}
      >
        <Cell className="cell-head">
          {canOpen ? (
            <button
              type="button"
              className="hbtn"
              aria-expanded={open}
              aria-controls={open ? detail : undefined}
            >
              <span className="chev">
                <svg
                  width="10"
                  height="10"
                  viewBox="0 0 10 10"
                  aria-hidden="true"
                >
                  <path
                    d="M3 1l4 4-4 4"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="1.5"
                  />
                </svg>
              </span>
              {name}
            </button>
          ) : (
            <span className="hbtn">
              <span className="chev" />
              {name}
            </span>
          )}
          {h.reportedName && h.reportedName !== h.name && (
            <span className="l2">{h.reportedName}</span>
          )}
        </Cell>
        <Cell label="State">
          {off ? (
            <OffMark label="off" />
          ) : (
            <span className={`whitespace-nowrap ${state.className}`}>
              <Dot tone={state.tone} />
              {state.text}
            </span>
          )}
          {h.error && <span className="l2 warn-t">{h.error}</span>}
        </Cell>
        <Cell label="Last report">
          {h.lastSeen ? (
            <span className="whitespace-nowrap">
              <RelTime at={h.lastSeen} />
            </span>
          ) : (
            "—"
          )}
        </Cell>
        <Cell label="Agent">
          {h.agentVersion ? (
            <span className="ver" title={h.agentVersion}>
              {h.agentVersion}
            </span>
          ) : (
            "—"
          )}
        </Cell>
        <Cell label="Containers" className="cell-list">
          {h.lastSeen ? (
            <ContainerSummary containers={h.containers} now={now} />
          ) : (
            "—"
          )}
        </Cell>
        <Cell label="Not always on">
          <label
            className="inter"
            title="Being off is expected of this host: it raises no notification and shows as off instead of silent."
          >
            <input
              type="checkbox"
              aria-label={`Not always on: ${h.name}`}
              checked={saving ?? h.intermittent}
              disabled={saving !== undefined}
              onChange={(e) => onIntermittent(e.target.checked)}
            />
          </label>
        </Cell>
      </tr>
      {open && (
        <HostDetail id={detail} h={h} view={view} onView={onView} now={now} />
      )}
    </>
  );
}

const withContainers = (hosts: Host[]) =>
  hosts.filter((h) => h.containers.length > 0).map((h) => h.name);

// defaultOpen is which hosts are open while the URL says nothing: the only one
// with containers.
function defaultOpen(hosts: Host[]): string[] {
  const names = withContainers(hosts);
  return names.length === 1 ? names : [];
}

// openHosts is which hosts the URL opens, else those of byDefault. An empty
// "open" is all closed.
function openHosts(
  params: URLSearchParams,
  hosts: Host[],
  byDefault: string[],
): string[] {
  const open = params.has("open") ? params.getAll("open") : byDefault;
  return withContainers(hosts).filter((name) => open.includes(name));
}

function HostRows({
  hosts,
  saving,
  onIntermittent,
  now,
}: {
  hosts: Host[];
  saving: ReadonlyMap<string, boolean>;
  onIntermittent: (name: string, on: boolean) => void;
  now: number;
}) {
  const params = useQuery();
  // Per host name, here and not in its detail: closing a host keeps it.
  const [views, setViews] = useState<ReadonlyMap<string, View>>(new Map());
  // Settled on the first answer: a refresh must not close an open host.
  const [byDefault] = useState(() => defaultOpen(hosts));
  const open = openHosts(params, hosts, byDefault);

  function toggle(name: string) {
    const next = open.includes(name)
      ? open.filter((o) => o !== name)
      : [...open, name];
    const query = new URLSearchParams(params);
    query.delete("open");
    for (const o of next.length > 0 ? next : [""]) query.append("open", o);
    // Not a step for the back button to undo.
    setQuery(query, { replace: true, keepEmpty: ["open"] });
  }

  return hosts.map((h) => (
    <HostRow
      key={h.name}
      h={h}
      open={open.includes(h.name)}
      onToggle={() => toggle(h.name)}
      view={views.get(h.name) ?? defaultView}
      onView={(view) => setViews((v) => new Map(v).set(h.name, view))}
      saving={saving.get(h.name)}
      onIntermittent={(on) => onIntermittent(h.name, on)}
      now={now}
    />
  ));
}

// A chosen "Not always on". nth is which save it was, missing while the request
// is under way.
type Choice = { on: boolean; nth?: number };
type Failure = { on: boolean; error: Error };

function without<T>(map: ReadonlyMap<string, T>, name: string) {
  const next = new Map(map);
  next.delete(name);
  return next;
}

// useHosts loads the hosts and saves their "Not always on". saving is what was
// chosen and is not in the hosts yet, failures what was refused, each by host.
function useHosts() {
  // How many were saved. An answer asked for before a save may lack it, so each
  // keeps the count from when it was asked for.
  const saves = useRef(0);
  const load = useCallback(async () => {
    const asked = saves.current;
    return { hosts: await getHosts(), asked };
  }, []);
  const { data, error, reload } = useApi(load);
  const [choices, setChoices] = useState<ReadonlyMap<string, Choice>>(
    new Map(),
  );
  const [failures, setFailures] = useState<ReadonlyMap<string, Failure>>(
    new Map(),
  );

  async function save(name: string, on: boolean) {
    setChoices((c) => new Map(c).set(name, { on }));
    setFailures((f) => without(f, name));
    try {
      await setHostIntermittent(name, on);
      const nth = ++saves.current;
      setChoices((c) => new Map(c).set(name, { on, nth }));
    } catch (err) {
      setChoices((c) => without(c, name));
      setFailures((f) => new Map(f).set(name, { on, error: toError(err) }));
    }
    // After a failure too: the hub may have saved it all the same.
    reload();
  }

  const saving = new Map<string, boolean>();
  for (const [name, { on, nth }] of choices) {
    if (nth === undefined || !data || data.asked < nth) saving.set(name, on);
  }
  return { hosts: data?.hosts, error, reload, saving, failures, save };
}

export function HostsPage() {
  usePageTitle("Hosts");
  const { hosts, error, reload, saving, failures, save } = useHosts();
  const now = useNow();
  return (
    <>
      <h1 className="sr-only">Hosts</h1>
      {error && <ErrorNote error={error} onRetry={reload} stale={!!hosts} />}
      {[...failures].map(([name, failure]) => (
        <ErrorNote
          key={name}
          label={`Not saved for ${name}`}
          error={failure.error}
          onRetry={() => void save(name, failure.on)}
        />
      ))}
      <div className="panel">
        {hosts?.length === 0 ? (
          <Empty>
            <b>No hosts enrolled</b>
            <span className="code">{"smaug host add <name>"}</span> on the
            server enrols one and prints the token for its agent.
          </Empty>
        ) : (
          <table className="t hosts">
            <thead>
              <tr>
                <th className="col-host">Host</th>
                <th className="col-state">State</th>
                <th className="col-seen">Last report</th>
                <th className="col-agent">Agent</th>
                <th>Containers</th>
                <th className="col-inter">Not always on</th>
              </tr>
            </thead>
            <tbody>
              {hosts ? (
                <HostRows
                  hosts={hosts}
                  saving={saving}
                  onIntermittent={(name, on) => void save(name, on)}
                  now={now}
                />
              ) : (
                <SkeletonRows cols={columns} rows={3} />
              )}
            </tbody>
          </table>
        )}
      </div>
      {/* Explains the strip, which screen readers do not get either. */}
      {hosts?.some((h) => h.containers.length > 0) && (
        <p className="strip-legend" aria-hidden="true">
          <span>One tick per container, by its last log:</span>
          {legend.map(({ tick, text }) => (
            <span key={tick}>
              <i className={`tick ${tick}`} />
              {text}
            </span>
          ))}
        </p>
      )}
    </>
  );
}
