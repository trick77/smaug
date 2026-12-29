import { act, fireEvent, render, screen, within } from "@testing-library/react";

import { groupProblem, type GroupResult, type Problem } from "../api/client";
import { problem } from "../test/problems";
import { GroupDialog } from "./GroupDialog";

vi.mock("../api/client", () => ({ groupProblem: vi.fn() }));

const send = vi.mocked(groupProblem);

const result = (over: Partial<GroupResult> = {}): GroupResult => ({
  id: "g",
  template: "login of <*> with <*> from <*>",
  members: 2,
  state: "new",
  ...over,
});

beforeEach(() => {
  send.mockReset().mockResolvedValue(result());
  // jsdom has the element, but neither of these.
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
  HTMLDialogElement.prototype.close = function () {
    this.open = false;
  };
  vi.useFakeTimers();
});

afterEach(() => {
  vi.useRealTimers();
  const proto = HTMLDialogElement.prototype as Partial<HTMLDialogElement>;
  delete proto.showModal;
  delete proto.close;
});

function open(over: Partial<Problem> = {}) {
  const onGrouped = vi.fn();
  const onClose = vi.fn();
  const p = problem("p", {
    app: "mailcow",
    template: "login of amy with imap from <*>",
    ...over,
  });
  render(<GroupDialog problem={p} onGrouped={onGrouped} onClose={onClose} />);
  return { onGrouped, onClose };
}

const button = (name: string) => screen.getByRole("button", { name });
const pick = (word: string) => fireEvent.click(button(word));
// Lets the pause after a choice pass and the answer arrive.
const settle = () => act(async () => vi.advanceTimersByTimeAsync(1_000));

test("the words that vary are picked, a masked one is not on offer", async () => {
  open();
  expect(
    screen.getByRole("dialog", { name: "Group similar problems" }),
  ).toBeInTheDocument();
  expect(screen.getAllByRole("button").map((b) => b.textContent)).toEqual([
    "login",
    "of",
    "amy",
    "with",
    "imap",
    "from",
    "Cancel",
    "Group",
  ]);
  expect(within(screen.getByRole("group")).getByText("<*>")).toHaveClass("ph");
  const help = screen.getByText(/^Click each word/);
  expect(help).toHaveTextContent(
    "Click each word that changes from line to line, like a name or a number. " +
      "A clicked word turns orange and becomes <*>: any one word fits there. " +
      "All other words must match exactly. " +
      "Lines like this, already logged and later ones, become one problem.",
  );
  expect(within(help).getByText("<*>")).toHaveClass("ph");
  await settle();
  expect(button("Group")).toBeDisabled();
  expect(send).not.toHaveBeenCalled();
});

test.each([
  { what: "a message's", end: "relay.exam", want: "relay.exam…" },
  { what: "a group's", end: "<*>\u00a0…", want: "<*>\u00a0…" },
])("the word at $what cut is not on offer", ({ end, want }) => {
  open({ template: `login of amy at ${end}`, cut: true });
  expect(screen.getAllByRole("button").map((b) => b.textContent)).toEqual([
    "login",
    "of",
    "amy",
    "at",
    "Cancel",
    "Group",
  ]);
  const last = screen.getByRole("group").lastElementChild!;
  expect(last.textContent).toBe(want);
  expect(last).toHaveClass("ph");
});

test("a choice shows what it would merge, one request for quick clicks", async () => {
  open();
  pick("imap");
  pick("amy");
  expect(button("amy")).toHaveAttribute("aria-pressed", "true");
  expect(button("with")).toHaveAttribute("aria-pressed", "false");
  expect(button("Group")).toBeDisabled();
  await settle();
  expect(send).toHaveBeenCalledExactlyOnceWith("p", [2, 4], true);
  expect(screen.getByText("Matches 2 problems of mailcow")).toBeInTheDocument();
  expect(document.querySelector(".gd-tpl")).toHaveTextContent(
    "login of <*> with <*> from <*>",
  );
  expect(screen.queryByText(/^Joins/)).toBeNull();
  expect(button("Group")).toBeEnabled();

  // Without a word there is nothing to group again.
  pick("imap");
  pick("amy");
  expect(screen.queryByText(/^Matches/)).toBeNull();
  await settle();
  expect(send).toHaveBeenCalledTimes(1);
  expect(button("Group")).toBeDisabled();
});

test.each([
  { state: "ignored", want: "Joins a problem you ignored." },
  { state: "done", want: "Joins a problem you marked done." },
  { state: "known", want: "Joins a problem you marked known." },
] as const)("a group that is $state already", async ({ state, want }) => {
  send.mockResolvedValue(result({ state, members: 1 }));
  open();
  pick("amy");
  await settle();
  expect(screen.getByText("Matches 1 problem of mailcow")).toBeInTheDocument();
  expect(screen.getByText(want)).toBeInTheDocument();
});

test.each([
  { state: "ignored", lines: 1 },
  { state: "known", lines: 0 },
] as const)("a group of a problem that is $state", async ({ state, lines }) => {
  send.mockResolvedValue(result({ state }));
  open({ state });
  pick("amy");
  await settle();
  expect(screen.getByText("Matches 2 problems of mailcow")).toBeInTheDocument();
  expect(
    screen.queryAllByText("The group stays ignored, like this problem."),
  ).toHaveLength(lines);
  expect(screen.queryByText(/^Joins/)).toBeNull();
});

test("a refused choice says why, another one is tried anew", async () => {
  send.mockRejectedValueOnce(new Error("overlaps another group: login <*>"));
  open();
  pick("amy");
  await settle();
  expect(screen.getByRole("alert")).toHaveTextContent(
    /^overlaps another group: login <\*>$/,
  );
  expect(button("Group")).toBeDisabled();
  pick("imap");
  expect(screen.queryByRole("alert")).toBeNull();
  await settle();
  expect(button("Group")).toBeEnabled();
});

test("an answer to an earlier choice is dropped", async () => {
  const answers: ((r: GroupResult) => void)[] = [];
  send.mockImplementation(() => new Promise((r) => answers.push(r)));
  open();
  pick("amy");
  await settle();
  pick("imap");
  await act(async () => answers[0](result({ members: 7 })));
  expect(screen.queryByText(/^Matches/)).toBeNull();
  expect(button("Group")).toBeDisabled();
  await settle();
  expect(send).toHaveBeenLastCalledWith("p", [2, 4], true);
  await act(async () => answers[1](result({ members: 9 })));
  expect(screen.getByText("Matches 9 problems of mailcow")).toBeInTheDocument();
  expect(button("Group")).toBeEnabled();
});

test("Group saves the choice; a failure stays and can be tried again", async () => {
  const { onGrouped } = open();
  pick("amy");
  await settle();
  send.mockRejectedValueOnce(new Error("an app can have at most 50 groups"));
  fireEvent.click(button("Group"));
  expect(button("Group")).toBeDisabled();
  expect(send).toHaveBeenLastCalledWith("p", [2], false);
  await settle();
  expect(screen.getByRole("alert")).toHaveTextContent(
    "an app can have at most 50 groups",
  );
  expect(onGrouped).not.toHaveBeenCalled();

  const made = result({ members: 3 });
  send.mockResolvedValueOnce(made);
  fireEvent.click(button("Group"));
  await settle();
  expect(onGrouped).toHaveBeenCalledExactlyOnceWith(made);
});

test("Cancel and Esc close it", () => {
  const { onClose } = open();
  fireEvent.click(button("Cancel"));
  expect(onClose).toHaveBeenCalledTimes(1);
  // What a browser makes of Esc.
  fireEvent(
    screen.getByRole("dialog"),
    new Event("cancel", { cancelable: true }),
  );
  expect(onClose).toHaveBeenCalledTimes(2);
});
