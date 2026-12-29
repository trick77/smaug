// How large the Overview's parts were last time, so that their placeholders are
// as large and nothing jumps when the answers come. Numbers only: what the
// parts say never goes to the browser's disk.
const storageKey = "overview.sizes";

// More than any screen holds: a broken entry must not make an endless page.
const most = 20_000;

function read(): Record<string, unknown> {
  try {
    const all: unknown = JSON.parse(localStorage.getItem(storageKey) ?? "{}");
    return all && typeof all === "object"
      ? (all as Record<string, unknown>)
      : {};
  } catch {
    // Storage switched off, or not ours.
    return {};
  }
}

// sizeOf is the last size remembered under name, else fallback.
export function sizeOf(name: string, fallback: number): number {
  const n = read()[name];
  return typeof n === "number" && n >= 0 && n <= most ? n : fallback;
}

export function rememberSize(name: string, size: number) {
  const all = read();
  if (all[name] === size) return;
  try {
    localStorage.setItem(storageKey, JSON.stringify({ ...all, [name]: size }));
  } catch {
    // Full or switched off: the next visit starts with the default.
  }
}
