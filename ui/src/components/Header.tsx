// The top bar: wordmark, nav, and who is signed in.
import type { Me } from "../api/client";
import { Link, type Route } from "../router";

const nav = [
  { to: "/overview", label: "Overview", route: "overview" },
  { to: "/", label: "Logs", route: "logs" },
  { to: "/patterns", label: "Patterns", route: "patterns" },
  { to: "/hosts", label: "Hosts", route: "hosts" },
  { to: "/statistics", label: "Statistics", route: "statistics" },
] as const;

export function Header({
  route,
  me,
}: {
  route: Route;
  // me is unset while it loads or when it failed.
  me?: Me;
}) {
  const inSettings = route === "settings";
  const settings = (
    <Link
      to="/settings"
      className={inSettings ? "user-link on" : "user-link"}
      aria-current={inSettings ? "page" : undefined}
    >
      Settings
    </Link>
  );
  return (
    <header className="top">
      <Link to="/" className="wordmark">
        Smaug
      </Link>
      <nav className="nav" aria-label="Main">
        {nav.map((n) => {
          const on = route === n.route;
          return (
            <Link
              key={n.to}
              to={n.to}
              className={on ? "on" : undefined}
              aria-current={on ? "page" : undefined}
            >
              {n.label}
            </Link>
          );
        })}
      </nav>
      {me?.authDisabled ? (
        <div className="user">
          {settings}
          <span>Log-in is off</span>
        </div>
      ) : (
        <div className="user">
          {settings}
          {me && (
            <span className="user-name" title={me.name}>
              {me.name}
            </span>
          )}
          {/* A form, not a link: POST /logout clears the session, a GET could
              be fired by a prefetch. */}
          <form method="post" action="/logout">
            <button type="submit" className="signout">
              Log out
            </button>
          </form>
        </div>
      )}
    </header>
  );
}
