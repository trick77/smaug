// The app shell: the header and the page the URL names.
import { getMe } from "./api/client";
import { Header } from "./components/Header";
import { useApi } from "./data";
import { HostsPage } from "./pages/Hosts";
import { LogsPage } from "./pages/Logs";
import { OverviewPage } from "./pages/Overview";
import { PatternsPage } from "./pages/Patterns";
import { SettingsPage } from "./pages/Settings";
import { StatisticsPage } from "./pages/Statistics";
import { Link, usePageTitle, useRoute, type Route } from "./router";

function NotFoundPage() {
  usePageTitle("Not found");
  return (
    <>
      <h1 className="title">Page not found</h1>
      <Link to="/">Back to the logs</Link>
    </>
  );
}

const pages: Record<Route, () => React.JSX.Element> = {
  overview: OverviewPage,
  logs: LogsPage,
  patterns: PatternsPage,
  hosts: HostsPage,
  statistics: StatisticsPage,
  settings: SettingsPage,
  notfound: NotFoundPage,
};

export function App() {
  const route = useRoute();
  // Its regular refetch also notices an ended session: the 401 sends the
  // browser to the sign-in page.
  const me = useApi(getMe);
  const Page = pages[route];
  return (
    <>
      <Header route={route} me={me.data} />
      <main className="page">
        <Page />
      </main>
    </>
  );
}
