// Hosts: every enrolled host, whether its agent still reports, and which
// containers it sees, with the state of each one's log.
import { getHosts, type Container, type Host } from "../api/client";
import { Cell } from "../components/Cell";
import { Dot } from "../components/Dot";
import { Empty, SkeletonRows } from "../components/Empty";
import { ErrorNote } from "../components/ErrorNote";
import { RelTime } from "../components/RelTime";
import { useApi } from "../data";
import { usePageTitle } from "../router";

const states = {
  ok: { tone: "ok", text: "reporting", className: "" },
  stale: { tone: "warn", text: "silent", className: "warn-t" },
  never: { tone: undefined, text: "never reported", className: "text-faint" },
} as const;

function LogStatus({ c }: { c: Container }) {
  if (c.excluded) return <span className="text-faint">excluded</span>;
  if (!c.lastLog) return <span>no logs yet</span>;
  return (
    <span>
      last log <RelTime at={c.lastLog} />
    </span>
  );
}

function ContainerRow({ c }: { c: Container }) {
  return (
    <li>
      <span className="clist-name">{c.name}</span>
      <LogStatus c={c} />
      {c.error && <span className="l2 warn-t">{c.error}</span>}
    </li>
  );
}

function HostRow({ h }: { h: Host }) {
  const state = states[h.state];
  return (
    <tr>
      <Cell className="cell-head">
        <span className="text-ink">{h.name}</span>
        {h.reportedName && h.reportedName !== h.name && (
          <span className="l2">{h.reportedName}</span>
        )}
      </Cell>
      <Cell label="State">
        <span className={`whitespace-nowrap ${state.className}`}>
          <Dot tone={state.tone} />
          {state.text}
        </span>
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
        {h.agentVersion ? <span className="ver">{h.agentVersion}</span> : "—"}
      </Cell>
      <Cell label="Containers" className="cell-list">
        {h.lastSeen ? h.containers.length : "—"}
        {h.containers.length > 0 && (
          <ul className="clist">
            {h.containers.map((c) => (
              <ContainerRow key={`${c.runtime}/${c.name}/${c.id}`} c={c} />
            ))}
          </ul>
        )}
      </Cell>
    </tr>
  );
}

export function HostsPage() {
  usePageTitle("Hosts");
  const { data: hosts, error, reload } = useApi(getHosts);
  return (
    <>
      <h1 className="sr-only">Hosts</h1>
      {error && <ErrorNote error={error} onRetry={reload} stale={!!hosts} />}
      <div className="panel">
        {hosts?.length === 0 ? (
          <Empty>
            <b>No hosts enrolled</b>
            <span className="code">{"smaug host add <name>"}</span> on the
            server enrols one and prints the token for its agent.
          </Empty>
        ) : (
          <table className="t">
            <thead>
              <tr>
                <th>Host</th>
                <th>State</th>
                <th>Last report</th>
                <th>Agent</th>
                <th>Containers</th>
              </tr>
            </thead>
            <tbody>
              {hosts ? (
                hosts.map((h) => <HostRow key={h.name} h={h} />)
              ) : (
                <SkeletonRows cols={5} rows={3} />
              )}
            </tbody>
          </table>
        )}
      </div>
    </>
  );
}
