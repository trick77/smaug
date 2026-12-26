// API tokens: create one (its secret is shown once, right after), see when each
// was used and expires, revoke it.
import { useRef, useState, type FormEvent } from "react";

import {
  ApiError,
  createApiToken,
  deleteApiToken,
  getApiTokens,
  type ApiToken,
  type CreatedToken,
} from "../api/client";
import { Cell } from "../components/Cell";
import { Empty, SkeletonRows } from "../components/Empty";
import { ErrorNote } from "../components/ErrorNote";
import { formatDateTime, RelTime } from "../components/RelTime";
import { useApi } from "../data";
import { usePageTitle } from "../router";

const lifetimes = [
  { days: 30, label: "30 days" },
  { days: 90, label: "90 days" },
  { days: 0, label: "Never" },
];
const defaultDays = 90;

const messageOf = (err: unknown) =>
  err instanceof Error ? err.message : String(err);

function CreateForm({ onCreated }: { onCreated: (c: CreatedToken) => void }) {
  const [name, setName] = useState("");
  const [days, setDays] = useState(defaultDays);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy || !name.trim()) return;
    setBusy(true);
    setError("");
    try {
      onCreated(await createApiToken(name.trim(), days));
      setName("");
      setDays(defaultDays);
    } catch (err) {
      setError(messageOf(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <form className="panel" onSubmit={(e) => void submit(e)}>
      <div className="filters">
        <label className="field field-search">
          <span className="field-l">Name</span>
          <input
            type="text"
            className="ctl"
            placeholder="What will use it"
            autoComplete="off"
            maxLength={64}
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
        </label>
        <label className="field">
          <span className="field-l">Expires after</span>
          <select
            className="ctl"
            value={days}
            onChange={(e) => setDays(Number(e.target.value))}
          >
            {lifetimes.map((l) => (
              <option key={l.days} value={l.days}>
                {l.label}
              </option>
            ))}
          </select>
        </label>
        <button type="submit" className="btn" disabled={busy || !name.trim()}>
          Create token
        </button>
      </div>
      {error && (
        <p role="alert" className="form-error">
          Token not created: {error}
        </p>
      )}
    </form>
  );
}

function Created({
  created,
  onDone,
}: {
  created: CreatedToken;
  onDone: () => void;
}) {
  const [copied, setCopied] = useState<"" | "ok" | "failed">("");
  const secret = useRef<HTMLElement>(null);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(created.secret);
      setCopied("ok");
    } catch {
      setCopied("failed");
      if (secret.current)
        window.getSelection()?.selectAllChildren(secret.current);
    }
  };
  return (
    <section className="panel secret" aria-label="New token">
      <p>
        <b>{created.token.name}</b> is ready. Copy the token now: it is not
        shown again.
      </p>
      <div className="secret-row">
        <code ref={secret}>{created.secret}</code>
        <button type="button" className="btn" onClick={() => void copy()}>
          Copy
        </button>
        <button type="button" className="btn" onClick={onDone}>
          Done
        </button>
      </div>
      <p role="status" className="l2">
        {copied === "ok" && "Copied."}
        {copied === "failed" && "Could not copy. It is selected: copy by hand."}
        {!copied && (
          <>
            Send it as <span className="code">Authorization: Bearer …</span> to{" "}
            <span className="code">{window.location.origin}/api/v1/logs</span>
          </>
        )}
      </p>
    </section>
  );
}

function TokenRow({
  token,
  onRevoked,
}: {
  token: ApiToken;
  onRevoked: () => void;
}) {
  const [asking, setAsking] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  // Read once per row: the list reloads every half minute anyway.
  const [openedAt] = useState(() => Date.now());
  const expired =
    token.expiresAt !== null && Date.parse(token.expiresAt) <= openedAt;

  const revoke = async () => {
    setBusy(true);
    setError("");
    try {
      await deleteApiToken(token.id);
      onRevoked();
    } catch (err) {
      // Revoked elsewhere: what was asked for is so.
      if (err instanceof ApiError && err.status === 404) onRevoked();
      else setError(messageOf(err));
      setBusy(false);
    }
  };
  return (
    <tr>
      <Cell className="cell-head">
        <span className="text-ink">{token.name}</span>
        <span className="l2 code">{token.prefix}…</span>
      </Cell>
      <Cell label="Created">
        <RelTime at={token.createdAt} />
      </Cell>
      <Cell label="Last used">
        {token.lastUsedAt ? <RelTime at={token.lastUsedAt} /> : "never"}
      </Cell>
      <Cell label="Expires">
        {token.expiresAt === null ? (
          "never"
        ) : (
          <span className={expired ? "warn-t" : undefined}>
            {expired && "expired "}
            {formatDateTime(token.expiresAt)}
          </span>
        )}
      </Cell>
      <Cell className="cell-act">
        {asking ? (
          <span role="group" aria-label={`Revoke ${token.name}?`}>
            <button
              type="button"
              className="act warn-t"
              disabled={busy}
              onClick={() => void revoke()}
            >
              Revoke now
            </button>
            <button
              type="button"
              className="act"
              disabled={busy}
              onClick={() => setAsking(false)}
            >
              Keep
            </button>
          </span>
        ) : (
          <button
            type="button"
            className="act"
            aria-label={`Revoke ${token.name}`}
            onClick={() => setAsking(true)}
          >
            Revoke
          </button>
        )}
        {error && (
          <span role="alert" className="l2 warn-t">
            Not revoked: {error}
          </span>
        )}
      </Cell>
    </tr>
  );
}

export function TokensPage() {
  usePageTitle("API tokens");
  const { data, error, reload } = useApi(getApiTokens);
  const [created, setCreated] = useState<CreatedToken>();
  // Hidden at once, whenever the reload comes back. An id is never used again.
  const [revoked, setRevoked] = useState<number[]>([]);
  const tokens = data?.filter((t) => !revoked.includes(t.id));
  return (
    <>
      <h1 className="sr-only">API tokens</h1>
      <CreateForm
        onCreated={(c) => {
          setCreated(c);
          reload();
        }}
      />
      {created && (
        <Created
          key={created.token.id}
          created={created}
          onDone={() => setCreated(undefined)}
        />
      )}
      <p className="result">
        A token reads logs and hosts through the API. It cannot change anything.
      </p>
      {error && <ErrorNote error={error} onRetry={reload} stale={!!data} />}
      <div className="panel">
        {tokens?.length === 0 ? (
          <Empty>
            <b>No API tokens</b>
            Create one to read the logs from a script or an agent.
          </Empty>
        ) : (
          <table className="t">
            <thead>
              <tr>
                <th>Token</th>
                <th>Created</th>
                <th>Last used</th>
                <th>Expires</th>
                <th>
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {tokens ? (
                tokens.map((t) => (
                  <TokenRow
                    key={t.id}
                    token={t}
                    onRevoked={() => {
                      setRevoked((ids) => [...ids, t.id]);
                      if (created?.token.id === t.id) setCreated(undefined);
                      reload();
                    }}
                  />
                ))
              ) : (
                <SkeletonRows cols={5} rows={2} />
              )}
            </tbody>
          </table>
        )}
      </div>
    </>
  );
}
