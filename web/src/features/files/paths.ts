import { api, call, type Schema } from "@/api";

export type Entry = Schema["FileEntry"];

export const join = (folder: string, name: string) => (folder ? `${folder}/${name}` : name);
export const folderOf = (path: string) => path.slice(0, Math.max(0, path.lastIndexOf("/")));
export const nameOf = (path: string) => path.slice(path.lastIndexOf("/") + 1);

/** The largest file the editor opens. */
export const largestText = 1024 * 1024;
/** The largest file the control plane takes. */
export const largestUpload = 4 * 1024 ** 3;

/** Endings of files that are .zip files, some under the names that Bedrock gives them. */
const archives = ["zip", "mcworld", "mcpack", "mcaddon", "mctemplate"];
const notText = new Set([...archives, ..."jar gz tgz tar xz bz2 7z rar mca mcr dat dat_old nbt schem schematic litematic db sqlite mv png jpg jpeg gif webp ico ogg mp3 wav class so dll exe lock".split(" ")]);

const endingOf = (name: string) => name.slice(name.lastIndexOf(".") + 1).toLowerCase();

/** Whether the host can probably unzip a file. */
export const looksLikeArchive = (e: Entry) => e.type === "file" && e.name.includes(".") && archives.includes(endingOf(e.name));

/** Whether the editor can probably show a file. The host decides when it is opened. */
export const looksLikeText = (e: Entry) =>
  e.type === "file" && (e.size_bytes ?? 0) <= largestText && !notText.has(endingOf(e.name));

const byName = new Intl.Collator("en", { numeric: true, sensitivity: "base" });

/** Folders first, and numbers in names in the order people count. */
export const sorted = <T extends { name: string; type: string }>(items: T[]) =>
  [...items].sort((a, b) => Number(b.type === "folder") - Number(a.type === "folder") || byName.compare(a.name, b.name));

/** What is wrong with a name for a file or folder, or null. */
export function nameProblem(name: string, taken: readonly string[] = []): string | null {
  if (name === "." || name === "..") return "This name has a special meaning. Choose another one.";
  // eslint-disable-next-line no-control-regex -- these are what a name may not have
  if (/[/\\\u0000-\u001f\u007f]/.test(name)) return "A name cannot have slashes or control characters.";
  if (new TextEncoder().encode(name).length > 255) return "The name is too long.";
  if (taken.includes(name)) return "Something here has this name already.";
  return null;
}

export const contentUrl = (server: string, path: string) =>
  `/api/v1/instances/${server}/files/content${path ? `?${new URLSearchParams({ path })}` : ""}`;

/** The address of a view of the Files tab. */
export const show = (view: { path?: string; file?: string; view?: "settings" }) =>
  `?${new URLSearchParams(Object.entries(view).filter(([, v]) => v))}`;

export const folderQuery = (id: string, path: string) => ({
  queryKey: ["instance", id, "files", "folder", path],
  queryFn: () => call(api.GET("/instances/{id}/files", { params: { path: { id }, query: path ? { path } : {} } })),
});
