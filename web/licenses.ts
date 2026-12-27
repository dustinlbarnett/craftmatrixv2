import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import type { Plugin } from "vite";

const source = "https://github.com/dustinlbarnett/craftmatrixv2";

type Notice = { license: string; components: { name: string; url: string }[]; text: string };

const escape = (s: string) => s.replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;").replaceAll('"', "&quot;");

/** Reads a file from ../licenses. Its README describes the format. */
function read(file: string): Notice[] {
  return readFileSync(new URL(`../licenses/${file}`, import.meta.url), "utf8").split(`\n${"=".repeat(80)}\n`).map((part) => {
    const end = part.indexOf("\n\n");
    const [license = "", ...lines] = part.slice(0, end).split("\n");
    return { license, text: part.slice(end + 2), components: lines.map((line) => ({ name: line.slice(0, line.lastIndexOf(" ")), url: line.slice(line.lastIndexOf(" ") + 1) })) };
  });
}

/** The packages that the modules of a build come from. */
function packages(modules: Iterable<string>): Notice[] {
  const folders = new Set<string>();
  for (const id of modules) {
    const folder = /^.*\/node_modules\/(@[^/]+\/)?[^/]+/.exec(id)?.[0];
    if (folder && !id.startsWith("\0")) folders.add(folder);
  }
  const notices = new Map<string, Notice>();
  for (const folder of [...folders].sort()) {
    const { name, version, license } = JSON.parse(readFileSync(join(folder, "package.json"), "utf8")) as { name: string; version: string; license?: string };
    const files = readdirSync(folder).filter((f) => /^(licen[sc]e|copying|notice)(\.(md|txt))?$/i.test(f)).sort();
    if (!license || files.length === 0) throw new Error(`${name} has no license, so the console may not contain it`);
    const text = files.map((f) => readFileSync(join(folder, f), "utf8").trim()).join("\n\n");
    const notice = notices.get(license + text) ?? { license, text, components: [] };
    notice.components.push({ name: `${name} ${version}`, url: `https://www.npmjs.com/package/${name}/v/${version}` });
    notices.set(license + text, notice);
  }
  return [...notices.values()];
}

const html = (notices: Notice[]) => notices.map(({ license, components, text }) => `<details>
<summary>${escape(components.map((c) => c.name).join(", "))} <span>${escape(license)}</span></summary>
<ul>${components.map((c) => `<li><a href="${escape(c.url)}" target="_blank" rel="noreferrer">${escape(c.name)}</a></li>`).join("")}</ul>
<pre tabindex="0">${escape(text)}</pre>
</details>`).join("\n");

/** Fills licenses.html with the notices of everything that CraftMatrix passes on. */
export function licenses(): Plugin {
  return {
    name: "licenses",
    transformIndexHtml: {
      order: "post", // after the build knows what is in the console
      handler(page, { filename, bundle }) {
        if (!filename.endsWith("licenses.html")) return page;
        const modules = Object.values(bundle ?? {}).flatMap((file) => (file.type === "chunk" ? file.moduleIds : []));
        return page
          .replace("<!-- craftmatrix -->", () => html([{ license: "AGPL-3.0-only", components: [{ name: "CraftMatrix", url: source }], text: readFileSync(new URL("../LICENSE", import.meta.url), "utf8") }]))
          .replace("<!-- console -->", () => (bundle ? html(packages(modules)) : "<p>Only a built console lists its packages.</p>"))
          .replace("<!-- go -->", () => html(read("go.txt")))
          .replace("<!-- images -->", () => html(read("images.txt")));
      },
    },
  };
}
