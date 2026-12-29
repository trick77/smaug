// Combobox is a select with many options: its control is a text field, typing
// narrows the list.
import { useId, useLayoutEffect, useRef, useState } from "react";
import type { KeyboardEvent } from "react";
import { createPortal } from "react-dom";

import { place } from "./place";

export type Option = { value: string; label: string };

// Hit is an option and where the typed text is in its label, -1 while nothing
// is typed.
type Hit = Option & { at: number };

const isWordChar = /[\p{L}\p{N}]/u;

// narrow finds the options with text in their label, in any case: first those
// that begin with it, then those with a word that does, then the rest.
export function narrow(options: Option[], text: string): Hit[] {
  const wanted = text.toLowerCase();
  const found: (Hit & { rank: number })[] = [];
  for (const o of options) {
    const label = o.label.toLowerCase();
    const first = label.indexOf(wanted);
    if (first < 0) continue;
    let word = first;
    while (word > 0 && isWordChar.test(label[word - 1]))
      word = label.indexOf(wanted, word + 1);
    const at = word < 0 ? first : word;
    found.push({ ...o, at, rank: word < 0 ? 2 : word > 0 ? 1 : 0 });
  }
  return found.sort(
    (a, b) => a.rank - b.rank || a.label.localeCompare(b.label),
  );
}

function Label({ of: { label, at }, length }: { of: Hit; length: number }) {
  if (at < 0) return label;
  return (
    <>
      {label.slice(0, at)}
      <mark>{label.slice(at, at + length)}</mark>
      {label.slice(at + length)}
    </>
  );
}

export function Combobox({
  label,
  value,
  all,
  options,
  onChange,
}: {
  label: string;
  // "" for no choice.
  value: string;
  // The entry for no choice.
  all: string;
  options: Option[];
  // Not called for what is chosen already, like a select's.
  onChange: (value: string) => void;
}) {
  const [open, setOpen] = useState(false);
  // What is typed, undefined before anything is.
  const [typed, setTyped] = useState<string>();
  // The option the arrow keys are at, by value: the options may change while the
  // list is open.
  const [active, setActive] = useState("");
  const input = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLUListElement>(null);
  // The browser window lost the focus, not the field.
  const away = useRef(false);
  const byKey = useRef(false);
  const id = useId();

  const text = typed?.trim() ?? "";
  const none: Hit = { value: "", label: all, at: -1 };
  const hits = text
    ? narrow(options, text)
    : [none, ...options.map((o) => ({ ...o, at: -1 }))];
  const at = Math.max(
    0,
    hits.findIndex((h) => h.value === active),
  );
  const chosen = value
    ? (options.find((o) => o.value === value)?.label ?? value)
    : all;

  const show = () => {
    byKey.current = true;
    setActive(value);
    setOpen(true);
  };
  const close = () => {
    setOpen(false);
    setTyped(undefined);
  };
  const choose = (hit: Hit) => {
    close();
    if (hit.value !== value) onChange(hit.value);
  };

  // The list closed and the field still has the focus: what is typed next
  // replaces the name, it does not go on from it.
  useLayoutEffect(() => {
    if (!open && document.activeElement === input.current)
      input.current!.select();
  }, [open, chosen]);

  // On every render: the list's size changes with what is typed.
  useLayoutEffect(() => {
    if (!open) return;
    const onMove = () => {
      const anchor = input.current!.getBoundingClientRect();
      list.current!.style.minWidth = `${anchor.width}px`;
      place(list.current!, anchor, { align: "left", gap: 4 });
    };
    onMove();
    if (byKey.current)
      list.current!.children[at]?.scrollIntoView?.({ block: "nearest" });
    byKey.current = false;
    window.addEventListener("scroll", onMove, true);
    window.addEventListener("resize", onMove);
    return () => {
      window.removeEventListener("scroll", onMove, true);
      window.removeEventListener("resize", onMove);
    };
  });

  const onKeyDown = (e: KeyboardEvent) => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      if (!open) {
        show();
      } else if (hits.length > 0) {
        const step = e.key === "ArrowDown" ? 1 : hits.length - 1;
        byKey.current = true;
        setActive(hits[(at + step) % hits.length].value);
      }
    } else if (e.key === "Enter") {
      // It would send the form around it.
      e.preventDefault();
      if (open && hits.length > 0) choose(hits[at]);
    } else if (e.key === "Escape" && open) {
      e.preventDefault();
      close();
    }
  };

  return (
    <>
      <input
        ref={input}
        type="text"
        role="combobox"
        className={value ? "ctl combo on" : "ctl combo"}
        aria-label={label}
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        aria-autocomplete="list"
        aria-activedescendant={open && hits[at] ? `${id}-${at}` : undefined}
        autoComplete="off"
        spellCheck={false}
        value={typed ?? chosen}
        onFocus={(e) => {
          if (!away.current) {
            show();
            e.currentTarget.select();
          }
          away.current = false;
        }}
        onClick={(e) => {
          if (!open) show();
          // The click has put the caret into the name.
          if (typed === undefined) e.currentTarget.select();
        }}
        onBlur={(e) => {
          away.current = document.activeElement === e.currentTarget;
          close();
        }}
        onChange={(e) => {
          byKey.current = true;
          setOpen(true);
          setTyped(e.target.value);
          setActive("");
        }}
        onKeyDown={onKeyDown}
      />
      {open &&
        createPortal(
          <ul
            ref={list}
            id={id}
            role="listbox"
            className="combo-list"
            aria-label={label}
            // The field keeps the focus.
            onMouseDown={(e) => e.preventDefault()}
          >
            {hits.map((hit, i) => (
              <li
                key={hit.value}
                id={`${id}-${i}`}
                role="option"
                aria-selected={hit.value === value}
                className={i === at ? "at" : undefined}
                onMouseMove={() => i !== at && setActive(hit.value)}
                onClick={() => choose(hit)}
              >
                <span>
                  <Label of={hit} length={text.length} />
                </span>
              </li>
            ))}
            {hits.length === 0 && (
              <li role="option" aria-disabled="true" aria-selected="false">
                Nothing matches “{text}”
              </li>
            )}
          </ul>,
          document.body,
        )}
    </>
  );
}
