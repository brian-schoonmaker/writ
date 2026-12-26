/// <reference types="vitest/config" />
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// The console is served by `writ lab`, which embeds the build from
// internal/labui/dist. In development, `npm run dev` proxies the API to a
// running `writ lab` (make lab).
export default defineConfig({
  plugins: [react()],
  build: {
    outDir: "../../internal/labui/dist",
    emptyOutDir: true,
    sourcemap: false,
  },
  server: {
    port: 5173,
    fs: { allow: [".", "../../internal/webui"] }, // the shared stylesheet
    proxy: { "/api": "http://127.0.0.1:8799" },
  },
  test: {
    environment: "jsdom",
    include: ["src/**/*.test.{ts,tsx}"],
    setupFiles: ["src/test-setup.ts"],
  },
});
