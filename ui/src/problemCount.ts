// The number of new problems beside "Overview": read when the page changes and
// after a decision about one, never by itself.
import { useEffect, useState } from "react";

import { getProblemCount } from "./api/client";
import { usePath } from "./router";

const changedEvent = "app:problems";

// problemsChanged has the number read again.
export const problemsChanged = () =>
  window.dispatchEvent(new Event(changedEvent));

// useProblemCount is 0 until it is known. One that could not be read stays as
// it was: the Overview says what is wrong.
export function useProblemCount(): number {
  const path = usePath();
  const [tick, setTick] = useState(0);
  const [count, setCount] = useState(0);
  useEffect(() => {
    const onChange = () => setTick((t) => t + 1);
    window.addEventListener(changedEvent, onChange);
    return () => window.removeEventListener(changedEvent, onChange);
  }, []);
  useEffect(() => {
    let live = true;
    getProblemCount().then(
      (n) => {
        if (live) setCount(n);
      },
      () => {},
    );
    return () => {
      live = false;
    };
  }, [path, tick]);
  return count;
}
