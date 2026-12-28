import type { Schema } from "@/api";

type Line = Schema["LogLine"];

// Anyone can choose a player name, so a line only counts if it starts like
// those of MCXboxBroadcast. A false code would give someone else the account.
const start = String.raw`^\[[\d:]+ INFO\] \[geyser\]: \[mcxboxbroadcast\] (?:\[(?:Primary Session|Auth)\] )*`;
const codeLine = new RegExp(`${start}To sign in, use a web browser to open the page https://\\S+ and enter the code ([A-Z0-9]{6,12}) to authenticate\\.$`);
const accountLine = new RegExp(`${start}Successfully authenticated as (.{1,40}) \\(\\d+\\) with \\d+/\\d+ friends$`);

/** What to search the log for. */
export const searches = { code: "and enter the code", account: "Successfully authenticated as" };

// Microsoft does not accept a code for longer.
const codeMinutes = 15;

export type SignIn = { state: "waiting" } | { state: "code"; code: string } | { state: "signed_in"; account: string };

/** Reads from the log of a proxy whether MCXboxBroadcast has an account. */
export function signIn(lines: Line[], now: number): SignIn {
  for (const { text, time } of lines.toSorted((a, b) => Date.parse(b.time) - Date.parse(a.time))) {
    const account = accountLine.exec(text)?.[1];
    if (account) return { state: "signed_in", account };
    const code = codeLine.exec(text)?.[1];
    if (code) return now - Date.parse(time) < codeMinutes * 60_000 ? { state: "code", code } : { state: "waiting" };
  }
  return { state: "waiting" };
}
