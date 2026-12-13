import path from "node:path";
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// The build is embedded in the Go binary (internal/server/ui) and served at
// the site root; assets live at /assets. Dev: `make web-dev` serves on :5173
// and proxies the API and sign-in to a console on :8080.
export default defineConfig({
  base: "/",
  plugins: [react(), tailwindcss()],
  resolve: { alias: { "@": path.resolve(import.meta.dirname, "./src") } },
  build: {
    outDir: "../internal/server/ui",
    emptyOutDir: true,
    assetsDir: "assets",
    sourcemap: false,
  },
  server: {
    proxy: { "/api": "http://localhost:8080", "/auth": "http://localhost:8080" },
  },
});
