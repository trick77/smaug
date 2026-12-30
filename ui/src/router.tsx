// A small history router: the route is read from location, navigate pushes a
// history entry and tells the subscribers.
import {
  useEffect,
  useMemo,
  useSyncExternalStore,
  type AnchorHTMLAttributes,
} from "react";

export type Route =
  "overview" | "logs" | "hosts" | "statistics" | "settings" | "notfound";

const navEvent = "app:navigate";

const trimPath = (pathname: string) => pathname.replace(/\/+$/, "");

// parseRoute maps a path to a route.
export function parseRoute(pathname: string): Route {
  switch (trimPath(pathname)) {
    case "":
      return "overview";
    case "/logs":
      return "logs";
    case "/hosts":
      return "hosts";
    case "/statistics":
      return "statistics";
    case "/settings":
    case "/settings/tokens":
    case "/settings/notifications":
    case "/tokens": // the API tokens' old address: the page corrects it
      return "settings";
    default:
      return "notfound";
  }
}

// What only the Logs page has in its query.
const logsParams = [
  "q",
  "level",
  "host",
  "ownapp",
  "container",
  "stream",
  "field",
  "muted",
  "start",
  "end",
];

// movedTo is where a page's old address leads, undefined for one still in use:
// the logs were at "/", as in every notification sent before.
export function movedTo(
  pathname: string,
  params: URLSearchParams,
): string | undefined {
  const query = params.size > 0 ? `?${params}` : "";
  const app = params.get("app");
  switch (trimPath(pathname)) {
    case "":
      return logsParams.some((name) => params.has(name))
        ? `/logs${query}`
        : undefined;
    case "/overview":
      return `/${query}`;
    case "/patterns":
      return app ? `/?${new URLSearchParams({ app })}` : "/";
    default:
      return undefined;
  }
}

// logsUrl is the Logs page with these filters.
export const logsUrl = (filters: Record<string, string>) =>
  `/logs?${new URLSearchParams(filters)}`;

// navigate moves to an in-app URL: as a new history entry, or with replace in
// the place of this one.
export function navigate(
  to: string,
  { replace = false }: { replace?: boolean } = {},
) {
  if (replace) window.history.replaceState(null, "", to);
  else window.history.pushState(null, "", to);
  window.scrollTo(0, 0);
  window.dispatchEvent(new Event(navEvent));
}

function subscribe(onChange: () => void): () => void {
  window.addEventListener("popstate", onChange);
  window.addEventListener(navEvent, onChange);
  return () => {
    window.removeEventListener("popstate", onChange);
    window.removeEventListener(navEvent, onChange);
  };
}

// usePath is the URL's path without trailing slashes, "" for the root.
export function usePath(): string {
  return useSyncExternalStore(subscribe, () =>
    trimPath(window.location.pathname),
  );
}

export function useRoute(): Route {
  return parseRoute(usePath());
}

// useQuery is the URL's query, the same object until it changes.
export function useQuery(): URLSearchParams {
  const search = useSyncExternalStore(subscribe, () => window.location.search);
  return useMemo(() => new URLSearchParams(search), [search]);
}

// setQuery puts params, without its empty values but those of keepEmpty, into
// the URL of the page shown: as a new history entry, or with replace in the
// place of this one.
export function setQuery(
  params: URLSearchParams,
  {
    replace = false,
    keepEmpty = [],
  }: { replace?: boolean; keepEmpty?: string[] } = {},
) {
  const query = new URLSearchParams(
    [...params].filter(
      ([name, value]) => value !== "" || keepEmpty.includes(name),
    ),
  ).toString();
  const to = window.location.pathname + (query && `?${query}`);
  if (replace) window.history.replaceState(null, "", to);
  else window.history.pushState(null, "", to);
  window.dispatchEvent(new Event(navEvent));
}

// sep is the middot between title parts, an en space on each side.
const ensp = String.fromCharCode(0x2002);
export const sep = `${ensp}·${ensp}`;

// usePageTitle sets the document title: "Smaug · <page>".
export function usePageTitle(page: string) {
  useEffect(() => {
    document.title = `Smaug${sep}${page}`;
  }, [page]);
}

type LinkProps = Omit<AnchorHTMLAttributes<HTMLAnchorElement>, "href"> & {
  to: string;
};

// Link is a real anchor whose plain left clicks navigate inside the app; the
// others (new tab, new window, download) stay with the browser. An onClick that
// prevents the default keeps the page.
export function Link({ to, onClick, ...rest }: LinkProps) {
  return (
    <a
      {...rest}
      href={to}
      onClick={(e) => {
        onClick?.(e);
        if (e.defaultPrevented) return;
        if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)
          return;
        e.preventDefault();
        navigate(to);
      }}
    />
  );
}
