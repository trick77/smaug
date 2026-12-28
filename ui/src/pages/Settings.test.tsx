import { fireEvent, render, screen, within } from "@testing-library/react";

import {
  ApiError,
  getApiTokens,
  getNotificationChannels,
  sendTestNotification,
} from "../api/client";
import { sep } from "../router";
import fixture from "../test/fixtures/notifications.json";
import { SettingsPage } from "./Settings";

vi.mock("../api/client", async (original) => ({
  ...(await original<typeof import("../api/client")>()),
  getApiTokens: vi.fn(),
  getNotificationChannels: vi.fn(),
  sendTestNotification: vi.fn(),
}));

const channels = vi.mocked(getNotificationChannels);
const sendTest = vi.mocked(sendTestNotification);

beforeEach(() => {
  vi.mocked(getApiTokens).mockReset().mockResolvedValue([]);
  channels.mockReset().mockResolvedValue(fixture.channels);
  sendTest.mockReset();
});

afterEach(() => {
  window.history.replaceState(null, "", "/");
});

function open(path: string) {
  window.history.replaceState(null, "", path);
  render(<SettingsPage />);
}

const testButton = () =>
  screen.getByRole("button", { name: "Send test notification" });
const section = (name: string) =>
  screen.getByRole("heading", { level: 2, name });

test("the path names the section, the list leads to the other", async () => {
  open("/settings");
  expect(document.title).toBe(`Smaug${sep}Settings`);
  expect(section("API tokens")).toBeInTheDocument();
  expect(await screen.findByText("No API tokens")).toBeInTheDocument();
  const list = within(screen.getByRole("navigation", { name: "Settings" }));
  expect(list.getByRole("link", { current: "page" })).toHaveTextContent(
    "API tokens",
  );

  fireEvent.click(list.getByRole("link", { name: "Notifications" }));
  expect(window.location.pathname).toBe("/settings/notifications");
  expect(section("Notifications")).toBeInTheDocument();
  expect(await screen.findByText(/pushover/)).toBeInTheDocument();
  expect(list.getByRole("link", { current: "page" })).toHaveTextContent(
    "Notifications",
  );
  expect(screen.queryByText("No API tokens")).toBeNull();
});

test("the tokens' old address is replaced", async () => {
  const entries = window.history.length;
  open("/tokens");
  expect(await screen.findByText("No API tokens")).toBeInTheDocument();
  expect(window.location.pathname).toBe("/settings/tokens");
  expect(window.history.length).toBe(entries);
});

test("lists the channels and says which are on", async () => {
  channels.mockResolvedValue([
    ...fixture.channels,
    { type: "ntfy", label: "phone", on: true },
    { type: "ntfy", label: "ntfy 2", on: true },
  ]);
  open("/settings/notifications");
  const items = (await screen.findByText(/pushover/)).closest("ul")!;
  expect(
    within(items)
      .getAllByRole("listitem")
      .map((li) => li.textContent),
  ).toEqual(["pushover on", "ntfy off", "ntfy (phone) on", "ntfy 2 on"]);
  expect(screen.getByText("BACKEND_NOTIFY_URLS")).toBeInTheDocument();
  expect(
    screen.getByText(
      "New problems of level error, and done ones that come back",
    ),
  ).toBeInTheDocument();
  expect(testButton()).toBeEnabled();
});

test.each([
  { list: [], reason: "BACKEND_NOTIFY_URLS is empty." },
  {
    list: [{ type: "ntfy", label: "ntfy", on: false }],
    reason: "No channel is on.",
  },
])("without a channel on there is no test: $reason", async (c) => {
  channels.mockResolvedValue(c.list);
  open("/settings/notifications");
  expect(await screen.findByText(c.reason)).toBeInTheDocument();
  expect(testButton()).toBeDisabled();
  expect(testButton()).toHaveAccessibleDescription(c.reason);
});

test("a test says how it went for each channel", async () => {
  let answer = (_: { sent: string[]; failed: string[] }) => {};
  sendTest.mockReturnValue(new Promise((resolve) => (answer = resolve)));
  open("/settings/notifications");
  await screen.findByText(/pushover/);
  fireEvent.click(testButton());
  expect(testButton()).toBeDisabled();
  answer({ sent: ["pushover"], failed: ["phone"] });
  expect(await screen.findByText("pushover: sent")).toBeInTheDocument();
  expect(screen.getByText("phone: failed")).toHaveClass("failed");
  expect(testButton()).toBeEnabled();
  expect(sendTest).toHaveBeenCalledTimes(1);
});

test("a refused test says why, the next one clears it", async () => {
  sendTest
    .mockRejectedValueOnce(new ApiError(429, "a test is already being sent"))
    .mockResolvedValue({ sent: ["pushover"], failed: [] });
  open("/settings/notifications");
  await screen.findByText(/pushover/);
  fireEvent.click(testButton());
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "Not sent: a test is already being sent",
  );
  fireEvent.click(testButton());
  expect(await screen.findByText("pushover: sent")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("channels that did not load offer a retry", async () => {
  channels.mockRejectedValueOnce(new Error("internal error"));
  open("/settings/notifications");
  expect(await screen.findByRole("alert")).toHaveTextContent("internal error");
  expect(testButton()).toBeDisabled();
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  expect(await screen.findByText(/pushover/)).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
});
