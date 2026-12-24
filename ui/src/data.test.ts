import { act, renderHook, waitFor } from "@testing-library/react";

import { refreshMs, useApi } from "./data";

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
