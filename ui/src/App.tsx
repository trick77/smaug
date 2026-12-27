// The app shell: the header and the page the URL names.
import { useEffect } from "react";

import { getMe } from "./api/client";
import { Header } from "./components/Header";
import { useApi } from "./data";
import { HostsPage } from "./pages/Hosts";
import { LogsPage } from "./pages/Logs";
import { OverviewPage } from "./pages/Overview";
import { SettingsPage } from "./pages/Settings";
import { StatisticsPage } from "./pages/Statistics";
import { useProblemCount } from "./problemCount";
import {
  Link,
  movedTo,
  navigate,
  usePageTitle,
  usePath,
  useQuery,
  useRoute,
  type Route,
} from "./router";

function NotFoundPage() {
  usePageTitle("Not found");
  return (
    <>
      <h1 className="title">Page not found</h1>
      <Link to="/">Back to the overview</Link>
    </>
  );
}

// MovedPage is an old address, on its way to the new one.
function MovedPage({ to }: { to: string }) {
  useEffect(() => navigate(to, { replace: true }), [to]);
  return null;
}

const pages: Record<Route, () => React.JSX.Element> = {
  overview: OverviewPage,
  logs: LogsPage,
  hosts: HostsPage,
  statistics: StatisticsPage,
  settings: SettingsPage,
  notfound: NotFoundPage,
};

export function App() {
  const route = useRoute();
  const moved = movedTo(usePath(), useQuery());
  const problems = useProblemCount();
  // Its regular refetch also notices an ended session: the 401 sends the
  // browser to the sign-in page.
  const me = useApi(getMe);
  const Page = pages[route];
  return (
    <>
      <Header route={route} me={me.data} problems={problems} />
      <main className="page">
        {moved ? <MovedPage to={moved} /> : <Page />}
      </main>
    </>
  );
}
