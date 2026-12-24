// Logs: a placeholder until the viewer for the collected lines is built.
import { Empty } from "../components/Empty";
import { Link, usePageTitle } from "../router";

export function LogsPage() {
  usePageTitle("Logs");
  return (
    <>
      <h1 className="title">Logs</h1>
      <div className="panel">
        <Empty>
          <b>No log viewer yet</b>
          Smaug is already collecting log lines, but cannot show them here yet.
          When each container last logged is on <Link to="/hosts">Hosts</Link>.
        </Empty>
      </div>
    </>
  );
}
