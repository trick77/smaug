// A small history router: the route is read from location, navigate pushes a
// history entry and tells the subscribers.
import {
  useEffect,
  useSyncExternalStore,
  type AnchorHTMLAttributes,
} from "react";

export type Route = "logs" | "hosts" | "notfound";

const navEvent = "app:navigate";

// parseRoute maps a path to a route.
export function parseRoute(pathname: string): Route {
  const path = pathname.replace(/\/+$/, "");
  if (path === "") return "logs";
  if (path === "/hosts") return "hosts";
  return "notfound";
}

// navigate moves to an in-app URL.
export function navigate(to: string) {
  window.history.pushState(null, "", to);
  window.scrollTo?.(0, 0);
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

export function useRoute(): Route {
  return parseRoute(
    useSyncExternalStore(subscribe, () => window.location.pathname),
  );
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
// others (new tab, new window, download) stay with the browser.
export function Link({ to, ...rest }: LinkProps) {
  return (
    <a
      {...rest}
      href={to}
      onClick={(e) => {
        if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)
          return;
        e.preventDefault();
        navigate(to);
      }}
    />
  );
}
