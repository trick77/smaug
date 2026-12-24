// Logs: nothing to show until the agents send log lines.
import { Empty } from "../components/Empty";
import { Link, usePageTitle } from "../router";

export function LogsPage() {
  usePageTitle("Logs");
  return (
    <>
      <h1 className="title">Logs</h1>
      <div className="panel">
        <Empty>
          <b>No logs yet</b>
          Agents do not send log lines yet. They already report which containers
          they see, on <Link to="/hosts">Hosts</Link>.
        </Empty>
      </div>
    </>
  );
}
