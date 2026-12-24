import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  // The sign-in routes go to the server too, so `npm run dev` can sign in.
  // Open the dev server as http://localhost:5173: the session cookies are
  // Secure, which browsers accept over plain http on localhost only.
  server: {
    proxy: Object.fromEntries(
      ["/api", "/login", "/logout", "/auth"].map((p) => [
        p,
        // The hub scripts/dev.sh starts.
        "http://127.0.0.1:8141",
      ]),
    ),
  },
  build: {
    outDir: "../backend/web/dist",
    // ship empties the dir but for its .gitkeep before the build; vite's own
    // emptying would take the .gitkeep with it.
    emptyOutDir: false,
  },
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["./src/test/setup.ts"],
    // Hang guards. testTimeout stays above setup.ts's asyncUtilTimeout, so a
    // hung wait fails with its own message.
    testTimeout: 60_000,
    hookTimeout: 60_000,
    // Tests assert local times; CI runs in UTC.
    env: { TZ: "Europe/Zurich" },
    coverage: {
      provider: "v8",
      // lcov is what ship check reads (the UI floor and the patch gate; its
      // ui.test passes the reporters itself); text-summary is for humans.
      reporter: ["text-summary", "lcov"],
      reportsDirectory: "../coverage/ui",
      include: ["src/**/*.{ts,tsx}"],
      exclude: [
        "src/**/*.test.{ts,tsx}",
        "src/**/*.d.ts",
        "src/main.tsx",
        "src/test/**",
      ],
    },
  },
});
