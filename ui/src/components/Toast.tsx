// Toast says what a click did and takes it back where that is possible.
import { useEffect, useState } from "react";

import { ungroupProblem, type GroupResult } from "../api/client";
import { hold } from "../data";
import { toError } from "../load";
import { problemsText } from "./GroupDialog";

export const toastMs = 10_000;

// Notice is what a toast says, and how to take back what it is about.
export type Notice = {
  // Another notice is another toast, with its own ten seconds.
  key: string;
  text: string;
  undo?: () => Promise<void>;
};

// groupedNotice offers no Undo for a group that was widened: it would end the
// whole group, not this step.
export const groupedNotice = (
  { id, members }: GroupResult,
  widened: boolean,
): Notice => ({
  key: `${id} grouped`,
  text: `Grouped ${problemsText(members)}.`,
  undo: widened ? undefined : () => ungroupProblem(id),
});

export function Toast({
  notice: { text, undo },
  onUndone,
  onClose,
}: {
  notice: Notice;
  onUndone: () => void;
  onClose: () => void;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error>();
  useEffect(() => {
    // A failed undo stays until it is read.
    if (busy || error) return;
    const timer = window.setTimeout(onClose, toastMs);
    return () => window.clearTimeout(timer);
  }, [busy, error, onClose]);
  const takeBack = async (undo: () => Promise<void>) => {
    setBusy(true);
    setError(undefined);
    const release = hold();
    try {
      await undo();
      onUndone();
    } catch (err) {
      setError(toError(err));
      setBusy(false);
    } finally {
      release();
    }
  };
  return (
    <div className="toast" role="status">
      <span>{error ? `Could not undo: ${error.message}` : text}</span>
      {undo && (
        <button
          type="button"
          className="act"
          disabled={busy}
          onClick={() => void takeBack(undo)}
        >
          {error ? "Try again" : "Undo"}
        </button>
      )}
      {error && (
        <button type="button" className="act" onClick={onClose}>
          Close
        </button>
      )}
    </div>
  );
}
