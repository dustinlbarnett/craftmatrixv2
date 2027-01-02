import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import type { Plugin } from "vite";
import type { Day } from "virtual:whats-new";

const file = fileURLToPath(new URL("../docs/whats-new.md", import.meta.url));
const name = "virtual:whats-new";

/** Reads the days and their changes. A line in another form stops the build, so that no change gets lost. */
function read(text: string): Day[] {
  const days: Day[] = [];
  const list = text.slice(text.indexOf("\n## ")).split("\n");
  for (const line of list.filter((l) => l.trim())) {
    const date = /^## (\d{4}-\d{2}-\d{2})$/.exec(line)?.[1];
    const change = /^- \*\*(.+?)\*\*: ([^*`[\]]+)$/.exec(line);
    if (date) days.push({ date, changes: [] });
    else if (change && days.length) days.at(-1)!.changes.push({ name: change[1]!, text: change[2]!.charAt(0).toUpperCase() + change[2]!.slice(1) });
    else throw new Error(`docs/whats-new.md: this is neither a day nor a change: ${line}`);
  }
  return days;
}

/** Puts docs/whats-new.md into the console, so that the list always matches the installed version. */
export function whatsNew(): Plugin {
  return {
    name: "whats-new",
    resolveId: (id) => (id === name ? `\0${name}` : undefined),
    load(id) {
      if (id !== `\0${name}`) return;
      this.addWatchFile(file);
      return `export default ${JSON.stringify(read(readFileSync(file, "utf8")))}`;
    },
  };
}
