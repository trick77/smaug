import { act, renderHook, waitFor } from "@testing-library/react";

import { hold, refreshMs, useApi, usePoll } from "./data";

test("keeps the last data on an error and recovers on reload", async () => {
  const fetcher = vi
    .fn<() => Promise<string>>()
    .mockResolvedValueOnce("a")
    .mockRejectedValueOnce(new Error("down"))
    .mockRejectedValueOnce("plain")
    .mockResolvedValueOnce("b");
  const { result } = renderHook(() => useApi(fetcher));
  await waitFor(() => expect(result.current.data).toBe("a"));
  act(() => result.current.reload());
  await waitFor(() => expect(result.current.error?.message).toBe("down"));
  expect(result.current.data).toBe("a");
  act(() => result.current.reload());
  await waitFor(() => expect(result.current.error?.message).toBe("plain"));
  act(() => result.current.reload());
  await waitFor(() => expect(result.current.data).toBe("b"));
  expect(result.current.error).toBeUndefined();
});

test("polls, also after an error, until unmounted", async () => {
  vi.useFakeTimers();
  try {
    const fetcher = vi.fn(() => Promise.reject(new Error("down")));
    const { unmount } = renderHook(() => useApi(fetcher));
    for (let n = 2; n <= 3; n++) {
      await act(async () => {
        vi.advanceTimersByTime(refreshMs);
      });
      expect(fetcher).toHaveBeenCalledTimes(n);
    }
    unmount();
    vi.advanceTimersByTime(refreshMs);
    expect(fetcher).toHaveBeenCalledTimes(3);
  } finally {
    vi.useRealTimers();
  }
});

let hidden = false;
const show = (on: boolean) =>
  act(() => {
    hidden = !on;
    document.dispatchEvent(new Event("visibilitychange"));
  });
const pass = (ms: number) => act(() => void vi.advanceTimersByTime(ms));

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

const poll = () => {
  vi.useFakeTimers();
  hidden = false;
  vi.spyOn(document, "hidden", "get").mockImplementation(() => hidden);
  const run = vi.fn();
  return {
    run,
    ...renderHook(({ since }) => usePoll(run, since), {
      initialProps: { since: 0 },
    }),
  };
};

test("it runs every half minute, counted anew from a refresh by hand", () => {
  const { run, rerender, unmount } = poll();
  pass(refreshMs - 1);
  expect(run).not.toHaveBeenCalled();
  pass(1);
  expect(run).toHaveBeenCalledTimes(1);
  pass(refreshMs);
  expect(run).toHaveBeenCalledTimes(2);

  pass(refreshMs - 1);
  rerender({ since: 1 });
  pass(refreshMs - 1);
  expect(run).toHaveBeenCalledTimes(2);
  pass(1);
  expect(run).toHaveBeenCalledTimes(3);

  unmount();
  pass(3 * refreshMs);
  expect(run).toHaveBeenCalledTimes(3);
});

test("a hidden tab asks nothing, and at once when it is in view again", () => {
  const { run } = poll();
  show(false);
  pass(5 * refreshMs);
  expect(run).not.toHaveBeenCalled();
  show(true);
  expect(run).toHaveBeenCalledTimes(1);
  // The next one half a minute later.
  pass(refreshMs - 1);
  expect(run).toHaveBeenCalledTimes(1);
  pass(1);
  expect(run).toHaveBeenCalledTimes(2);
  // Not for a short look elsewhere.
  show(false);
  pass(refreshMs - 1);
  show(true);
  expect(run).toHaveBeenCalledTimes(2);
  pass(1);
  expect(run).toHaveBeenCalledTimes(3);
});

test("it waits for the last hold, then runs once", () => {
  const { run } = poll();
  const first = hold();
  const second = hold();
  pass(3 * refreshMs);
  first();
  // A second call releases nothing more.
  first();
  expect(run).not.toHaveBeenCalled();
  second();
  expect(run).toHaveBeenCalledTimes(1);
  pass(refreshMs);
  expect(run).toHaveBeenCalledTimes(2);
});

test("one that is gone while it waits runs no more", () => {
  const { run, unmount } = poll();
  const release = hold();
  pass(refreshMs);
  unmount();
  release();
  expect(run).not.toHaveBeenCalled();
});
