import type { Schema } from "@/api";

/** The largest file in MB. */
export const largest = 250;

export function fileProblem(file: Pick<File, "name" | "size">): string | null {
  if (!/\.(mcaddon|mcpack|zip)$/i.test(file.name)) return "Choose a .mcaddon, .mcpack or .zip file.";
  return file.size === 0 ? "The file is empty." : file.size > largest * 1024 * 1024 ? `The file is over ${largest} MB.` : null;
}

/** Add-ons that are on and only work with the experiment. */
export const needBeta = (data: Pick<Schema["AddonList"], "items">) => data.items.filter((a) => a.enabled && a.needs_beta_apis);

/** Joins names as in "A, B and C". */
export function namesOf(items: { name: string }[]): string {
  const names = items.map((i) => i.name);
  return names.length < 2 ? names.join("") : `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
}
