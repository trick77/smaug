import { rememberSize, sizeOf } from "./sizes";

test("a size is remembered by its name, else it is the default", () => {
  expect(sizeOf("apps", 8)).toBe(8);
  rememberSize("apps", 3);
  rememberSize("lists", 0);
  expect(sizeOf("apps", 8)).toBe(3);
  expect(sizeOf("lists", 100)).toBe(0);
  expect(sizeOf("other", 1)).toBe(1);
});

test.each([
  "not json",
  "null",
  "[]",
  '{"apps":"9"}',
  '{"apps":-1}',
  '{"apps":1e9}',
])("a broken entry %s counts as none and is written over", (entry) => {
  localStorage.setItem("overview.sizes", entry);
  expect(sizeOf("apps", 8)).toBe(8);
  rememberSize("apps", 5);
  expect(sizeOf("apps", 8)).toBe(5);
});

test("without storage the default stands", () => {
  const refused = () => {
    throw new Error("denied");
  };
  const spies = [
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(refused),
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(refused),
  ];
  try {
    rememberSize("apps", 5);
    expect(sizeOf("apps", 8)).toBe(8);
  } finally {
    spies.forEach((s) => s.mockRestore());
  }
});
