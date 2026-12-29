// Settings: the API tokens, and where notifications go. The URL names the
// section.
import { useEffect, useState } from "react";

import {
  getNotificationChannels,
  sendTestNotification,
  type NotificationChannel,
} from "../api/client";
import { Dot } from "../components/Dot";
import { ErrorNote } from "../components/ErrorNote";
import { useApi } from "../data";
import { Link, navigate, usePageTitle, usePath } from "../router";
import { TokensSection } from "./Tokens";

const announced = [
  "New problems of level error, and done ones that come back",
  "A daily reminder of those that go on",
  "Hosts silent for 10 minutes, and when they are back; not those marked not always on",
];

function Channels({ channels }: { channels: NotificationChannel[] }) {
  return (
    <ul>
      {channels.map((c, i) => (
        // Two channels may share type and label.
        <li key={i} className={c.on ? undefined : "text-muted"}>
          <Dot tone={c.on ? "ok" : undefined} />
          {/* A second one of a type is labelled "ntfy 2". */}
          {c.label.startsWith(c.type) ? c.label : `${c.type} (${c.label})`}{" "}
          <span className="text-muted">{c.on ? "on" : "off"}</span>
        </li>
      ))}
    </ul>
  );
}

function SendTest({ channels }: { channels?: NotificationChannel[] }) {
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<{ sent: string[]; failed: string[] }>();
  const [error, setError] = useState("");

  const send = async () => {
    setBusy(true);
    setResult(undefined);
    setError("");
    try {
      setResult(await sendTestNotification());
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };
  let reason = "";
  if (channels?.length === 0) reason = "BACKEND_NOTIFY_URLS is empty.";
  else if (channels?.every((c) => !c.on)) reason = "No channel is on.";
  return (
    <>
      <div className="kv-act">
        <button
          type="button"
          className="btn"
          disabled={busy || !channels || reason !== ""}
          aria-describedby={reason ? "test-reason" : undefined}
          onClick={() => void send()}
        >
          Send test notification
        </button>
        {reason && (
          <span id="test-reason" className="l2">
            {reason}
          </span>
        )}
      </div>
      <div role="status">
        {result && (
          <ul className="test-result">
            {result.sent.map((label, i) => (
              <li key={`sent-${i}`}>
                <Dot tone="ok" />
                {label}: sent
              </li>
            ))}
            {result.failed.map((label, i) => (
              <li key={`failed-${i}`} className="failed">
                <Dot tone="bad" />
                {label}: failed
              </li>
            ))}
          </ul>
        )}
      </div>
      {error && (
        <p role="alert" className="l2 warn-t">
          Not sent: {error}
        </p>
      )}
    </>
  );
}

function NotificationsSection() {
  const { data, error, reload } = useApi(getNotificationChannels);
  return (
    <>
      {error && <ErrorNote error={error} onRetry={reload} stale={!!data} />}
      <div className="panel">
        <dl className="kv row">
          <dt className="field-l">Channels</dt>
          <dd>
            {data ? (
              <Channels channels={data} />
            ) : (
              !error && <span className="skeleton" aria-hidden="true" />
            )}
            <p className="l2">
              Channels come from the environment variable{" "}
              <code className="code">BACKEND_NOTIFY_URLS</code>.
            </p>
          </dd>
        </dl>
        <dl className="kv row">
          <dt className="field-l">Announced</dt>
          <dd>
            <ul>
              {announced.map((a) => (
                <li key={a}>{a}</li>
              ))}
            </ul>
          </dd>
        </dl>
        <dl className="kv row">
          <dt className="field-l">Test</dt>
          <dd>
            <SendTest channels={data} />
          </dd>
        </dl>
      </div>
    </>
  );
}

const tokens = {
  path: "/settings/tokens",
  title: "API tokens",
  Section: TokensSection,
};
const notifications = {
  path: "/settings/notifications",
  title: "Notifications",
  Section: NotificationsSection,
};

export function SettingsPage() {
  usePageTitle("Settings");
  const path = usePath();
  // The page's address before there were settings.
  useEffect(() => {
    if (path === "/tokens") navigate(tokens.path, { replace: true });
  }, [path]);
  const shown = path === notifications.path ? notifications : tokens;
  return (
    <>
      <h1 className="sr-only">Settings</h1>
      <div className="set">
        <nav className="set-nav" aria-label="Settings">
          {[tokens, notifications].map((s) => (
            <Link
              key={s.path}
              to={s.path}
              className={s === shown ? "on" : undefined}
              aria-current={s === shown ? "page" : undefined}
            >
              {s.title}
            </Link>
          ))}
        </nav>
        <div className="set-body">
          <h2 className="sec-title">{shown.title}</h2>
          <shown.Section />
        </div>
      </div>
    </>
  );
}
