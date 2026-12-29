// The top bar: wordmark, nav, and who is signed in.
import type { Me } from "../api/client";
import { forgetAll } from "../load";
import { Link, type Route } from "../router";
import { IconButton } from "./IconButton";

const nav = [
  { to: "/", label: "Overview", route: "overview" },
  { to: "/logs", label: "Logs", route: "logs" },
  { to: "/hosts", label: "Hosts", route: "hosts" },
  { to: "/statistics", label: "Statistics", route: "statistics" },
] as const;

export function Header({
  route,
  problems,
  me,
}: {
  route: Route;
  // How many new ones there are, 0 shows nothing.
  problems: number;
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
              {n.route === "overview" && problems > 0 && (
                <>
                  {" "}
                  <span className="nav-n" title="New problems" aria-hidden>
                    {problems}
                  </span>
                  <span className="sr-only">{problems} new problems</span>
                </>
              )}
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
          <form method="post" action="/logout" onSubmit={forgetAll}>
            <IconButton type="submit" icon="logout" label="Log out" />
          </form>
        </div>
      )}
    </header>
  );
}
