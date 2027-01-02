import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { Marked } from "marked";
import type { Plugin } from "vite";
import { defineConfig } from "vitest/config";
import { licenses } from "./licenses.ts";
import { whatsNew } from "./whats-new.ts";

// The mock API by default. Point it at a real control plane to try the console on one.
const api = process.env.CRAFTMATRIX_API ?? "http://127.0.0.1:8080";
const proxy = { "/api": api, "/__mock": api };

/** Puts docs/install-guide.md into guide.html, so that the guide always matches the installed version. */
function installGuide(): Plugin {
  const marked = new Marked({
    renderer: {
      // The same ids as on GitHub, for the links inside the guide.
      heading({ tokens, depth, text }) {
        const id = text.toLowerCase().replace(/[^a-z0-9 _-]/g, "").replaceAll(" ", "-");
        return `<h${depth} id="${id}">${this.parser.parseInline(tokens)}</h${depth}>\n`;
      },
    },
    hooks: { postprocess: (html) => html.replaceAll("<table>", '<div class="table" tabindex="0"><table>').replaceAll("<pre>", '<pre tabindex="0">').replaceAll("</table>", "</table></div>") },
  });
  return {
    name: "install-guide",
    transformIndexHtml(html, { filename }) {
      if (!filename.endsWith("guide.html")) return html;
      const text = readFileSync(new URL("../docs/install-guide.md", import.meta.url), "utf8");
      return html.replace("<!-- docs/install-guide.md -->", () => marked.parse(text) as string);
    },
  };
}

export default defineConfig({
  plugins: [react(), installGuide(), licenses(), whatsNew()],
  resolve: { alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) } },
  // Small files stay files, so that a strict content security policy needs no exceptions.
  build: { rolldownOptions: { input: ["index.html", "guide.html", "licenses.html"] }, assetsInlineLimit: 0, chunkSizeWarningLimit: 600 },
  server: { proxy },
  preview: { proxy },
  test: { include: ["src/**/*.test.ts"] },
});
