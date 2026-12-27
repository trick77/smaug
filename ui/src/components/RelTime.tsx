// Times as people read them: "5 min ago", "19.11.2026".
import { useSyncExternalStore } from "react";

const minute = 60_000;
const hour = 60 * minute;
const day = 24 * hour;

// The clock relative times are measured against, refreshed twice a minute
// while anything shows one.
let now = Date.now();
const clockListeners = new Set<() => void>();
let clock: number | undefined;

function subscribeClock(onTick: () => void): () => void {
  clockListeners.add(onTick);
  if (clock === undefined) {
    now = Date.now();
    clock = window.setInterval(() => {
      now = Date.now();
      clockListeners.forEach((l) => l());
    }, 30_000);
  }
  return () => {
    clockListeners.delete(onTick);
    if (clockListeners.size === 0) {
      window.clearInterval(clock);
      clock = undefined;
    }
  };
}

function pad(n: number): string {
  return String(n).padStart(2, "0");
}

// formatDate is the local date as dd.mm.yyyy.
function formatDate(d: Date): string {
  return `${pad(d.getDate())}.${pad(d.getMonth() + 1)}.${d.getFullYear()}`;
}

// formatDateTime is the local date and time as dd.mm.yyyy hh:mm.
export function formatDateTime(iso: string): string {
  const d = new Date(iso);
  return `${formatDate(d)} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// relativeShort is how long ago iso is, without the "ago", falling back to the
// date beyond a month. A time slightly ahead (the hub's clock against the
// browser's) is now.
export function relativeShort(iso: string, at: number): string {
  const diff = at - Date.parse(iso);
  if (diff < minute) return "just now";
  if (diff < hour) return `${Math.floor(diff / minute)} min`;
  if (diff < day) return `${Math.floor(diff / hour)} h`;
  if (diff >= 30 * day) return formatDate(new Date(iso));
  const days = Math.floor(diff / day);
  return `${days} day${days === 1 ? "" : "s"}`;
}

// relative says how long ago iso is.
export function relative(iso: string, at: number): string {
  const diff = at - Date.parse(iso);
  const short = relativeShort(iso, at);
  return diff < minute || diff >= 30 * day ? short : `${short} ago`;
}

// spanSince is the time from iso to at in its largest unit: "3 h", "12 days".
export function spanSince(iso: string, at: number): string {
  const span = Math.max(minute, at - Date.parse(iso));
  if (span < hour) return `${Math.floor(span / minute)} min`;
  if (span < day) return `${Math.floor(span / hour)} h`;
  const days = Math.floor(span / day);
  return `${days} day${days === 1 ? "" : "s"}`;
}

// useNow is the clock relative times are measured against.
export const useNow = () => useSyncExternalStore(subscribeClock, () => now);

export function RelTime({ at }: { at: string }) {
  const clockNow = useNow();
  return (
    <time dateTime={at} title={formatDateTime(at)}>
      {relative(at, clockNow)}
    </time>
  );
}
