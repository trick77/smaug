// vitest setupFiles entry (vite.config.ts `test.setupFiles`): jest-dom's matchers on vitest's `expect`.
// Testing Library's cleanup runs by itself between tests (test.globals).
import "@testing-library/jest-dom/vitest";
import { configure } from "@testing-library/react";

import { forgetAll } from "../load";

// A hang guard: findBy* and waitFor must not fail because a loaded machine is slow.
configure({ asyncUtilTimeout: 30_000 });

// Each test opens the page anew.
beforeEach(() => {
  forgetAll();
  localStorage.clear();
});

// jsdom has no layout: its scrollTo only prints "Not implemented".
window.scrollTo = () => {};
