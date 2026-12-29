// GroupDialog merges problems that differ only in some words: the user picks
// those words in one problem's template and sees what the group would hold.
import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";

import {
  groupProblem,
  type GroupResult,
  type Problem,
  type ProblemState,
} from "../api/client";
import { hold, useHold } from "../data";
import { toError } from "../load";
import { Template } from "./Template";

const dryRunMs = 300;

export const problemsText = (n: number) =>
  `${n.toLocaleString("en-US")} ${n === 1 ? "problem" : "problems"}`;

// The group can be a problem that is there already, with a state of its own.
const joins: Record<ProblemState, string> = {
  new: "Joins a problem that is new.",
  known: "Joins a problem you marked known.",
  done: "Joins a problem you marked done.",
  ignored: "Joins a problem you ignored.",
};

// Answer is what the hub said to a dry run for exactly these words.
type Answer = { words: number[]; result?: GroupResult; error?: Error };

export function GroupDialog({
  problem: p,
  onGrouped,
  onClose,
}: {
  problem: Pick<Problem, "id" | "template" | "cut" | "app" | "state">;
  onGrouped: (result: GroupResult) => void;
  onClose: () => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  // The chosen words' indices, ascending. Every choice is a new array: its
  // identity tells an answer to it from one to an earlier choice.
  const [words, setWords] = useState<number[]>([]);
  const [answer, setAnswer] = useState<Answer>();
  const [sending, setSending] = useState(false);
  const [failure, setFailure] = useState<Error>();
  useHold(true);

  // A layout effect closes it while it is still in the page: only then the
  // focus goes back to the button that opened it.
  useLayoutEffect(() => {
    const el = dialog.current;
    el?.showModal?.();
    return () => el?.close?.();
  }, []);

  useEffect(() => {
    if (words.length === 0) return;
    let live = true;
    const timer = window.setTimeout(() => {
      groupProblem(p.id, words, true).then(
        (result) => {
          if (live) setAnswer({ words, result });
        },
        (err: unknown) => {
          if (live) setAnswer({ words, error: toError(err) });
        },
      );
    }, dryRunMs);
    return () => {
      live = false;
      window.clearTimeout(timer);
    };
  }, [p.id, words]);

  const toggle = (i: number) => {
    setFailure(undefined);
    setWords(
      words.includes(i)
        ? words.filter((w) => w !== i)
        : [...words, i].sort((a, b) => a - b),
    );
  };
  const confirm = async () => {
    setSending(true);
    setFailure(undefined);
    // Its own: the dialog may be closed before the answer.
    const release = hold();
    try {
      onGrouped(await groupProblem(p.id, words, false));
    } catch (err) {
      setFailure(toError(err));
      setSending(false);
    } finally {
      release();
    }
  };

  const current = answer?.words === words ? answer : undefined;
  const result = current?.result;
  const error = failure ?? current?.error;
  return (
    <dialog
      ref={dialog}
      className="gd"
      aria-labelledby={titleId}
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
    >
      <div className="gd-body">
        <h2 id={titleId} className="sec-title">
          Group similar problems
        </h2>
        <p className="gd-help">
          Click each word that changes from line to line, like a name or a
          number. A clicked word turns orange and becomes{" "}
          <span className="ph">{"<*>"}</span>: any one word fits there. All
          other words must match exactly. Lines like this, already logged and
          later ones, become one problem.
        </p>
        <div
          className="gd-words"
          role="group"
          aria-label="Words of the message"
        >
          {/* Split as the hub does it, the indices have to be the same. */}
          {p.template.split(" ").map((word, i, all) =>
            p.cut && i === all.length - 1 ? (
              <span key={i} className="ph" title="The message goes on here.">
                {/* A group's template has its own ellipsis. */}
                {word.endsWith("…") ? word : `${word}…`}
              </span>
            ) : word === "<*>" ? (
              <span key={i} className="ph">
                {word}
              </span>
            ) : (
              <button
                key={i}
                type="button"
                className="gd-word"
                aria-pressed={words.includes(i)}
                disabled={sending}
                onClick={() => toggle(i)}
              >
                {word}
              </button>
            ),
          )}
        </div>
        <div className="gd-result" aria-live="polite">
          {words.length === 0 ? (
            <p>No word picked yet.</p>
          ) : result ? (
            <>
              <p className="gd-tpl">
                <Template text={result.template} />
              </p>
              <p>
                <b>
                  Matches {problemsText(result.members)} of {p.app}
                </b>
              </p>
              {result.state !== p.state ? (
                <p>{joins[result.state]}</p>
              ) : (
                // The Logs page does not say that a line's problem is ignored.
                result.state === "ignored" && (
                  <p>The group stays ignored, like this problem.</p>
                )
              )}
            </>
          ) : (
            !error && <p>Looking for matches…</p>
          )}
        </div>
        {error && (
          <p className="gd-error" role="alert">
            {error.message}
          </p>
        )}
      </div>
      <div className="gd-do">
        <button type="button" className="btn btn-s" onClick={onClose}>
          Cancel
        </button>
        <button
          type="button"
          className="btn btn-s gd-go"
          disabled={!result || sending}
          onClick={() => void confirm()}
        >
          Group
        </button>
      </div>
    </dialog>
  );
}
