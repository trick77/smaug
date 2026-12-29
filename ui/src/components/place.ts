// place puts a fixed box below what it belongs to, or above it where the window
// ends: outside the panel, which would clip it.
export function place(
  box: HTMLElement,
  anchor: DOMRect,
  { align, gap }: { align: "left" | "right"; gap: number },
) {
  const margin = 8;
  const { width, height } = box.getBoundingClientRect();
  const { clientWidth, clientHeight } = document.documentElement;
  const within = (at: number, size: number, room: number) =>
    Math.max(margin, Math.min(at, room - margin - size));
  const below = anchor.bottom + gap;
  const top =
    below + height > clientHeight - margin ? anchor.top - gap - height : below;
  const left = align === "left" ? anchor.left : anchor.right - width;
  box.style.top = `${within(top, height, clientHeight)}px`;
  box.style.left = `${within(left, width, clientWidth)}px`;
}
