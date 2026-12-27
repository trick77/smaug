import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";

import {
  ApiError,
  createApiToken,
  deleteApiToken,
  getApiTokens,
  type ApiToken,
} from "../api/client";
import { TokensSection } from "./Tokens";

vi.mock("../api/client", async (original) => ({
  ...(await original<typeof import("../api/client")>()),
  createApiToken: vi.fn(),
  deleteApiToken: vi.fn(),
  getApiTokens: vi.fn(),
}));

const list = vi.mocked(getApiTokens);
const create = vi.mocked(createApiToken);
const revoke = vi.mocked(deleteApiToken);
const writeText = vi.fn();

beforeEach(() => {
  list.mockReset().mockResolvedValue([]);
  create.mockReset();
  revoke.mockReset().mockResolvedValue(undefined);
  writeText.mockReset().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

function token(over: Partial<ApiToken>): ApiToken {
  return {
    id: 1,
    name: "mac",
    prefix: "api_abcd",
    createdAt: new Date().toISOString(),
    expiresAt: null,
    lastUsedAt: null,
    ...over,
  };
}

const button = (name: string) => screen.getByRole("button", { name });
const rowOf = (name: string) => within(screen.getByText(name).closest("tr")!);

test("a created token shows its secret until Done", async () => {
  create.mockResolvedValue({ token: token({}), secret: "api_abcdSECRET" });
  render(<TokensSection />);
  expect(await screen.findByText("No API tokens")).toBeInTheDocument();
  expect(button("Create token")).toBeDisabled();

  list.mockResolvedValue([token({})]);
  fireEvent.change(screen.getByRole("textbox", { name: "Name" }), {
    target: { value: " mac " },
  });
  fireEvent.change(screen.getByRole("combobox", { name: "Expires after" }), {
    target: { value: "0" },
  });
  fireEvent.click(button("Create token"));
  expect(await screen.findByText("api_abcdSECRET")).toBeInTheDocument();
  expect(create).toHaveBeenCalledExactlyOnceWith("mac", 0);
  expect(await screen.findByText("api_abcd…")).toBeInTheDocument();
  expect(screen.getByRole("textbox", { name: "Name" })).toHaveValue("");

  fireEvent.click(button("Copy"));
  expect(await screen.findByText("Copied.")).toBeInTheDocument();
  expect(writeText).toHaveBeenCalledWith("api_abcdSECRET");
  fireEvent.click(button("Done"));
  expect(screen.queryByText("api_abcdSECRET")).toBeNull();
});

test("a failed copy selects the secret; a failed creation says why", async () => {
  create
    .mockRejectedValueOnce(new Error("internal error"))
    .mockResolvedValue({ token: token({}), secret: "api_abcdSECRET" });
  writeText.mockRejectedValue(new Error("denied"));
  render(<TokensSection />);
  const name = screen.getByRole("textbox", { name: "Name" });
  fireEvent.change(name, { target: { value: "mac" } });
  fireEvent.click(button("Create token"));
  expect(await screen.findByRole("alert")).toHaveTextContent(
    "Token not created: internal error",
  );
  expect(name).toHaveValue("mac");
  fireEvent.click(button("Create token"));
  await screen.findByText("api_abcdSECRET");
  expect(screen.queryByRole("alert")).toBeNull();
  fireEvent.click(button("Copy"));
  expect(await screen.findByText(/copy by hand/)).toBeInTheDocument();
  expect(window.getSelection()?.toString()).toBe("api_abcdSECRET");
});

test("each token says when it was used and expires", async () => {
  list.mockResolvedValue([
    token({ id: 3, name: "forever" }),
    token({
      id: 2,
      name: "used",
      lastUsedAt: new Date(Date.now() - 5.5 * 60_000).toISOString(),
      expiresAt: "2999-01-01T12:00:00Z",
    }),
    token({ id: 1, name: "over", expiresAt: "2020-01-01T12:00:00Z" }),
  ]);
  render(<TokensSection />);
  await screen.findByText("forever");
  expect(rowOf("forever").getAllByText("never")).toHaveLength(2);
  expect(rowOf("used").getByText("5 min ago")).toBeInTheDocument();
  expect(rowOf("used").queryByText(/expired/)).toBeNull();
  expect(rowOf("over").getByText(/^expired 01\.01\.2020/)).toHaveClass(
    "warn-t",
  );
});

test("revoking asks first and hides the token at once", async () => {
  list.mockResolvedValue([
    token({ id: 2, name: "two" }),
    token({ id: 1, name: "one" }),
  ]);
  revoke
    .mockRejectedValueOnce(new Error("internal error"))
    .mockResolvedValueOnce(undefined)
    .mockRejectedValueOnce(new ApiError(404, "no such token"));
  render(<TokensSection />);
  await screen.findByText("two");
  fireEvent.click(button("Revoke two"));
  fireEvent.click(button("Keep"));
  expect(revoke).not.toHaveBeenCalled();

  fireEvent.click(button("Revoke two"));
  fireEvent.click(button("Revoke now"));
  expect(await screen.findByRole("alert")).toHaveTextContent("internal error");
  // The list still answers with both, as one asked for before the revoke does.
  fireEvent.click(button("Revoke now"));
  await waitFor(() => expect(screen.queryByText("two")).toBeNull());
  expect(revoke).toHaveBeenLastCalledWith(2);

  // Revoked elsewhere meanwhile: gone all the same.
  fireEvent.click(button("Revoke one"));
  fireEvent.click(button("Revoke now"));
  expect(await screen.findByText("No API tokens")).toBeInTheDocument();
});
