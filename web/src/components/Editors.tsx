import { GripVertical } from "lucide-react";
import { lazy, Suspense, useState, type ComponentProps, type ReactNode } from "react";
import { IconButton } from "./Button";
import { Loading } from "./Status";
import css from "./Editors.module.css";

// The editor is large, and most screens have none.
const CodeEditor = lazy(() => import("./CodeEditor"));

/** A text file, with line numbers, colors and search (Ctrl+F). Tab moves on, as everywhere else. */
export function CodeField(props: ComponentProps<typeof CodeEditor>) {
  return <Suspense fallback={<Loading label="Loading the editor" />}><CodeEditor {...props} /></Suspense>;
}

/** A list in an order that matters. Rows move by dragging or with their buttons. */
export function OrderedEditor<T>({ label, items, itemKey, itemName, onChange, children, removeLabel = "Remove" }: {
  label: string; items: T[]; itemKey: (item: T) => string; itemName: (item: T) => string; onChange: (items: T[]) => void; children: (item: T, index: number) => ReactNode; removeLabel?: string;
}) {
  const [dragged, setDragged] = useState<string | null>(null);
  function move(from: number, to: number) {
    const next = [...items];
    const [item] = next.splice(from, 1);
    if (item !== undefined) next.splice(to, 0, item);
    onChange(next);
  }
  return (
    <ol className={css.ordered} aria-label={label}>
      {items.map((item, i) => {
        const key = itemKey(item);
        const name = itemName(item);
        return (
          <li key={key} data-dragged={dragged === key || undefined}
            onDragOver={(e) => {
              if (dragged === null) return;
              e.preventDefault();
              const from = items.findIndex((x) => itemKey(x) === dragged);
              if (from >= 0 && from !== i) move(from, i);
            }}
            onDrop={(e) => e.preventDefault()}>
            <span className={css.grip} draggable aria-hidden="true" onDragStart={(e) => { e.dataTransfer.effectAllowed = "move"; e.dataTransfer.setData("text/plain", name); setDragged(key); }} onDragEnd={() => setDragged(null)}><GripVertical size={16} /></span>
            <div className={css.item}>{children(item, i)}</div>
            <div className={css.buttons}>
              <IconButton icon="up" label={`Move ${name} up`} disabled={i === 0} onClick={() => move(i, i - 1)} />
              <IconButton icon="down" label={`Move ${name} down`} disabled={i === items.length - 1} onClick={() => move(i, i + 1)} />
              <IconButton icon="close" label={`${removeLabel} ${name}`} onClick={() => onChange(items.filter((_, n) => n !== i))} />
            </div>
          </li>
        );
      })}
    </ol>
  );
}

/** Filters and tools above a list or log. */
export function Toolbar({ label, children, end }: { label: string; children: ReactNode; end?: ReactNode }) {
  return <div className={css.toolbar} role="group" aria-label={label}><div className={css.tools}>{children}</div>{end && <div className={css.end}>{end}</div>}</div>;
}

/** A few choices of which one is on, such as a time range. */
export function Segments<T extends string>({ label, value, options, onChange }: { label: string; value: T; options: { value: T; label: string }[]; onChange: (value: T) => void }) {
  return (
    <div className={css.segments} role="group" aria-label={label}>
      {options.map((o) => <button key={o.value} type="button" aria-pressed={o.value === value} onClick={() => onChange(o.value)}>{o.label}</button>)}
    </div>
  );
}
