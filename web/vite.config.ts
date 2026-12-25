import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

// The mock API by default. Point it at a real control plane to try the console on one.
const api = process.env.CRAFTMATRIX_API ?? "http://127.0.0.1:8080";
const proxy = { "/api": api, "/__mock": api };

export default defineConfig({
  plugins: [react()],
  resolve: { alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) } },
  server: { proxy },
  preview: { proxy },
  test: { include: ["src/**/*.test.ts"] },
});
