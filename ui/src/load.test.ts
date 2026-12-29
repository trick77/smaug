import { act, renderHook, waitFor } from "@testing-library/react";

import { hold } from "./data";
import { forget, forgetAll, useLoad, useSettled } from "./load";

// A request the test answers by hand.
function manual() {
  const answers: ((value: string) => void)[] = [];
  const load = vi.fn(
    () => new Promise<string>((resolve) => answers.push(resolve)),
  );
  const answer = (i: number, value: string) =>
    act(async () => answers[i](value));
  return { load, answer };
}

const page = (load: () => Promise<string>) =>
  renderHook(({ trigger }) => useLoad(load, trigger), {
    initialProps: { trigger: 0 },
  });

test("a refresh never runs beside a request, one asked for joins it", async () => {
  const { load, answer } = manual();
  const { result, rerender } = page(load);
  expect(result.current.busy).toBe(true);
  act(() => result.current.refresh());
  expect(load).toHaveBeenCalledTimes(1);
  await answer(0, "one");
  expect(result.current.busy).toBe(false);

  act(() => result.current.refresh());
  expect(load).toHaveBeenCalledTimes(2);
  // Nobody waits for it, until somebody asks.
  expect(result.current).toMatchObject({ loading: true, busy: false });
  rerender({ trigger: 1 });
  expect(load).toHaveBeenCalledTimes(2);
  expect(result.current.busy).toBe(true);
  await answer(1, "two");
  expect(result.current).toMatchObject({
    data: "two",
    busy: false,
    asked: true,
  });
});

test("a refresh that failed by itself is only late, the next one goes on", async () => {
  const load = vi
    .fn<() => Promise<string>>()
    .mockResolvedValueOnce("one")
    .mockRejectedValueOnce(new Error("down"))
    .mockResolvedValueOnce("two");
  const { result } = page(load);
  await waitFor(() => expect(result.current.data).toBe("one"));
  act(() => result.current.refresh());
  await waitFor(() => expect(result.current.late?.message).toBe("down"));
  expect(result.current).toMatchObject({
    data: "one",
    loading: false,
    error: undefined,
  });
  act(() => result.current.refresh());
  await waitFor(() => expect(result.current.data).toBe("two"));
  expect(result.current.late).toBeUndefined();
});

test("a failure told to the user keeps its place until the user takes it away", async () => {
  const load = vi
    .fn<() => Promise<string>>()
    .mockResolvedValueOnce("one")
    .mockRejectedValueOnce(new Error("down"))
    .mockRejectedValueOnce(new Error("still down"))
    .mockResolvedValueOnce("two");
  const { result } = page(load);
  await waitFor(() => expect(result.current.data).toBe("one"));
  act(() => result.current.retry());
  await waitFor(() => expect(result.current.error?.message).toBe("down"));
  act(() => result.current.refresh());
  await waitFor(() => expect(result.current.late?.message).toBe("still down"));
  expect(result.current).toMatchObject({
    error: { message: "down" },
    recovered: false,
  });
  act(() => result.current.refresh());
  await waitFor(() => expect(result.current.data).toBe("two"));
  expect(result.current).toMatchObject({
    error: { message: "down" },
    recovered: true,
  });
  act(() => result.current.hide());
  expect(result.current.error).toBeUndefined();
});

test("without data any failure is told", async () => {
  const load = vi.fn<() => Promise<string>>().mockRejectedValue("down");
  const { result } = page(load);
  await waitFor(() => expect(result.current.error?.message).toBe("down"));
  act(() => result.current.refresh());
  // It stands while the next is under way.
  expect(result.current).toMatchObject({
    loading: true,
    error: { message: "down" },
  });
  await waitFor(() => expect(result.current.loading).toBe(false));
  load.mockResolvedValue("one");
  act(() => result.current.refresh());
  await waitFor(() => expect(result.current.data).toBe("one"));
  expect(result.current.error).toBeUndefined();
});

test("one asked for stays so when it is asked again by itself", async () => {
  const { load, answer } = manual();
  const { result } = page(load);
  await answer(0, "one");
  act(() => result.current.retry());
  act(() => result.current.reload());
  expect(result.current.busy).toBe(true);
  await answer(2, "two");
  expect(result.current).toMatchObject({ data: "two", asked: true });
});

test("a refresh starts only once nothing holds", async () => {
  const { load, answer } = manual();
  const { result } = page(load);
  await answer(0, "one");
  const release = hold();
  act(() => result.current.refresh());
  expect(load).toHaveBeenCalledTimes(1);
  act(release);
  expect(load).toHaveBeenCalledTimes(2);
  await answer(1, "two");
  expect(result.current.data).toBe("two");
});

test("an answer that comes while something holds is asked for again", async () => {
  const { load, answer } = manual();
  const { result } = page(load);
  await answer(0, "one");
  act(() => result.current.refresh());
  const release = hold();
  await answer(1, "from before the change");
  expect(result.current.data).toBe("one");
  act(release);
  expect(load).toHaveBeenCalledTimes(3);
  await answer(2, "two");
  expect(result.current.data).toBe("two");
});

test("an answer asked for shows plainly, one that came by itself is settled", async () => {
  const { load, answer } = manual();
  const { result } = renderHook(() => {
    const loaded = useLoad(load, 0);
    const { shown, show } = useSettled(
      loaded,
      (data) => data,
      (before, next, of) => `${before}+${next}(${of})`,
    );
    return { ...loaded, shown, show };
  });
  expect(result.current.shown).toBeUndefined();
  await answer(0, "a");
  expect(result.current.shown).toBe("a");
  act(() => result.current.refresh());
  await answer(1, "b");
  expect(result.current.shown).toBe("a+b(a)");
  act(() => result.current.refresh());
  await answer(2, "c");
  expect(result.current.shown).toBe("a+b(a)+c(b)");
  act(() => result.current.show());
  expect(result.current.shown).toBe("c");
  // One under way when it is asked for is one asked for.
  act(() => result.current.refresh());
  act(() => result.current.retry());
  await answer(4, "d");
  expect(result.current.shown).toBe("d");
});

test("after a failure asked for, one that comes by itself is still settled", async () => {
  const load = vi
    .fn<() => Promise<string>>()
    .mockResolvedValueOnce("a")
    .mockRejectedValueOnce(new Error("down"))
    .mockResolvedValueOnce("b");
  const { result } = renderHook(() => {
    const loaded = useLoad(load, 0);
    const { shown } = useSettled(
      loaded,
      (data) => data,
      (before, next) => `${before}+${next}`,
    );
    return { ...loaded, shown };
  });
  await waitFor(() => expect(result.current.shown).toBe("a"));
  act(() => result.current.retry());
  await waitFor(() => expect(result.current.error).toBeDefined());
  act(() => result.current.refresh());
  await waitFor(() => expect(result.current.data).toBe("b"));
  expect(result.current.shown).toBe("a+b");
});

const open = (load: () => Promise<string>, key = "a") =>
  renderHook(() => useLoad(load, 0, "kind", key));

test("a page one comes back to begins with the last answer and asks again", async () => {
  const { load, answer } = manual();
  const first = open(load);
  expect(first.result.current).toMatchObject({ data: undefined });
  await answer(0, "one");
  const { at } = first.result.current;
  first.unmount();

  const second = open(load);
  expect(second.result.current).toMatchObject({
    data: "one",
    at,
    loading: true,
    stale: true,
  });
  expect(load).toHaveBeenCalledTimes(2);
  await answer(1, "two");
  expect(second.result.current).toMatchObject({ data: "two", loading: false });
});

test("the last answer is one to the same question only", async () => {
  const load = vi.fn().mockResolvedValue("one");
  const first = open(load, "24h");
  await waitFor(() => expect(first.result.current.data).toBe("one"));
  first.unmount();
  const { load: slow } = manual();
  expect(open(slow, "7d").result.current.data).toBeUndefined();
  expect(open(slow, "24h").result.current.data).toBe("one");
  // Nor one of another kind, or of none.
  const other = renderHook(() => useLoad(slow, 0));
  expect(other.result.current.data).toBeUndefined();
});

test.each([
  { what: "its kind", drop: () => forget("kind") },
  { what: "all", drop: forgetAll },
])("forgetting $what leaves nothing to begin with", async ({ drop }) => {
  const { load, answer } = manual();
  const first = open(load);
  await answer(0, "one");
  first.unmount();
  // One left while it loads: its answer is not kept either.
  const second = open(load);
  drop();
  second.unmount();
  await answer(1, "from before");
  expect(open(load).result.current.data).toBeUndefined();
});
