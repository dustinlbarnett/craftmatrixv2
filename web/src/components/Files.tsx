import { useRef, useState, type DragEvent, type ReactNode } from "react";
import { Upload } from "lucide-react";
import { Link } from "react-router";
import { icons, type IconName } from "./icons";
import css from "./Files.module.css";

/** A file from the person's computer. The path includes the folders it was in. */
export type LocalFile = { path: string; file: File };

/** Lets the person choose files or one folder. Call it from a click. */
export function pickFiles(folder: boolean, onFiles: (files: LocalFile[]) => void) {
  const input = document.createElement("input");
  input.type = "file";
  input.multiple = true;
  input.webkitdirectory = folder;
  input.onchange = () => onFiles([...(input.files ?? [])].map((file) => ({ path: file.webkitRelativePath || file.name, file })));
  input.click();
}

/** Starts a download without leaving the page. */
export function startDownload(url: string) {
  const link = document.createElement("a");
  link.href = url;
  link.download = "";
  link.click();
}

/** An area that takes files and folders dragged in from the computer. */
export function DropArea({ hint, onFiles, disabled, children }: { hint: string; onFiles: (files: LocalFile[]) => void; disabled?: boolean; children: ReactNode }) {
  const [over, setOver] = useState(false);
  const depth = useRef(0); // entering a child also leaves its parent
  const takes = (e: DragEvent) => !disabled && e.dataTransfer.types.includes("Files");
  function end() {
    depth.current = 0;
    setOver(false);
  }
  return (
    <div className={css.area}
      onDragEnter={(e) => { if (takes(e)) { depth.current++; setOver(true); } }}
      onDragLeave={(e) => { if (takes(e) && --depth.current <= 0) end(); }}
      onDragOver={(e) => { if (takes(e)) e.preventDefault(); }}
      onDrop={(e) => {
        if (!takes(e)) return;
        e.preventDefault();
        end();
        void dropped(e.dataTransfer).then((files) => { if (files.length > 0) onFiles(files); });
      }}>
      {children}
      {over && <div className={css.over}><Upload size={24} aria-hidden="true" />{hint}</div>}
    </div>
  );
}

async function dropped(data: DataTransfer): Promise<LocalFile[]> {
  // The browser forgets the list as soon as this function waits for something.
  const entries = [...data.items].flatMap((item) => item.webkitGetAsEntry?.() ?? []);
  if (entries.length === 0) return [...data.files].map((file) => ({ path: file.name, file }));
  return (await Promise.all(entries.map(inside))).flat();
}

async function inside(entry: FileSystemEntry): Promise<LocalFile[]> {
  if (entry.isFile) {
    const file = await new Promise<File>((done, fail) => (entry as FileSystemFileEntry).file(done, fail));
    return [{ path: entry.fullPath.replace(/^\//, ""), file }];
  }
  const reader = (entry as FileSystemDirectoryEntry).createReader();
  const out: LocalFile[] = [];
  // One call gives only the next hundred entries or so.
  for (;;) {
    const some = await new Promise<FileSystemEntry[]>((done, fail) => reader.readEntries(done, fail));
    if (some.length === 0) return out;
    for (const e of some) out.push(...(await inside(e)));
  }
}

/** Where the person is in a tree of folders. The last step is the open one. */
export function Breadcrumbs({ label, steps }: { label: string; steps: { label: string; to?: string; onOpen?: () => void }[] }) {
  return (
    <nav aria-label={label}>
      <ol className={css.crumbs}>
        {steps.map((s, i) => (
          <li key={i}>
            {i === steps.length - 1 ? <span aria-current="page" className={css.here}>{s.label}</span>
              : s.to !== undefined ? <Link to={s.to} className={css.crumb}>{s.label}</Link>
              : <button type="button" className={css.crumb} onClick={s.onOpen}>{s.label}</button>}
          </li>
        ))}
      </ol>
    </nav>
  );
}

/** A name with the icon of what it is. `to` or `onOpen` opens it. */
export function FileName({ icon, name, to, onOpen, note }: { icon: IconName; name: string; to?: string; onOpen?: () => void; note?: ReactNode }) {
  const Icon = icons[icon];
  return (
    <span className={css.name}>
      <Icon size={17} aria-hidden="true" className={css.icon} />
      <span>
        {to !== undefined ? <Link to={to} className={css.open}>{name}</Link> : onOpen ? <button type="button" className={css.open} onClick={onOpen}>{name}</button> : name}
        {note && <span className={css.note}>{note}</span>}
      </span>
    </span>
  );
}
