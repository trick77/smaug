// Dot repeats in colour what the words beside it say.
export function Dot({ tone }: { tone?: "ok" | "warn" | "bad" }) {
  return (
    <span className={tone ? `dot dot-${tone}` : "dot"} aria-hidden="true" />
  );
}
