import { act, renderHook, waitFor } from "@testing-library/react";

import { forget, forgetAll, useLoad } from "./load";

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
