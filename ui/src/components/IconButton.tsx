// IconButton: a button that is only an icon, the same everywhere: never a
// frame, its name as tooltip.
import type { ButtonHTMLAttributes, ReactNode } from "react";

const icons = {
  refresh: (
    <>
      <path d="M20.5 12a8.5 8.5 0 1 1-2.5-6" />
      <path d="M20.5 3.5V8H16" />
    </>
  ),
  trash: <path d="M4 7h16M9 7V4h6v3M6.5 7l.9 13h9.2l.9-13" />,
  logout: <path d="M9 4H5v16h4M14 8l4 4-4 4M18 12H9" />,
} satisfies Record<string, ReactNode>;

type Props = Omit<
  ButtonHTMLAttributes<HTMLButtonElement>,
  "aria-label" | "children" | "className" | "title"
> & {
  icon: keyof typeof icons;
  label: string;
  // What it asked for runs: the icon spins.
  busy?: boolean;
};

export function IconButton({
  icon,
  label,
  busy = false,
  type = "button",
  ...rest
}: Props) {
  return (
    <button
      {...rest}
      type={type}
      className={busy ? "ibtn busy" : "ibtn"}
      title={label}
      aria-label={label}
      aria-busy={busy || undefined}
    >
      <svg viewBox="0 0 24 24" aria-hidden="true">
        {icons[icon]}
      </svg>
    </button>
  );
}
