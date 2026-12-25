import type { ReactNode } from "react";
import { useEffect, useRef, useState } from "react";
import { Button } from "./Button";
import css from "./Console.module.css";

/** Something to paste in a terminal. */
export function CopyText({ label, text, secret }: { label: string; text: string; secret?: boolean }) {
  const [copied, setCopied] = useState(false);
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false); // the text stays on screen to select by hand
    }
  }
  return (
    <figure className={css.copy} aria-label={label}>
      <pre className={secret ? css.secret : undefined}>{text}</pre>
      <Button small icon={copied ? "done" : "copy"} onClick={copy} label={`Copy ${label.toLowerCase()}`}>{copied ? "Copied" : "Copy"}</Button>
    </figure>
  );
}

export type ConsoleLine = { key: string; time?: string; text: string; tone?: "normal" | "warn" | "bad" | "muted" };

function mark(text: string, find?: string): ReactNode {
  if (!find) return text;
  const out: ReactNode[] = [];
  const low = text.toLowerCase();
  const want = find.toLowerCase();
  let from = 0;
  for (let at = low.indexOf(want); at >= 0; at = low.indexOf(want, from)) {
    out.push(text.slice(from, at), <mark key={at}>{text.slice(at, at + want.length)}</mark>);
    from = at + want.length;
  }
  return [...out, text.slice(from)];
}

/** Console output. With `follow`, it stays at the newest line until the person scrolls up. */
export function ConsoleView({ label, lines, find, follow, before, tall }: { label: string; lines: ConsoleLine[]; find?: string; follow?: boolean; before?: ReactNode; tall?: boolean }) {
  const box = useRef<HTMLDivElement>(null);
  const atEnd = useRef(true);
  useEffect(() => {
    const el = box.current;
    if (el && follow && atEnd.current) el.scrollTop = el.scrollHeight;
  }, [lines, follow]);
  return (
    <div ref={box} className={`${css.console} ${tall ? css.tall : ""}`} role="log" aria-live="off" aria-label={label} tabIndex={0}
      onScroll={(e) => { const el = e.currentTarget; atEnd.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40; }}>
      {before && <div className={css.before}>{before}</div>}
      {lines.map((l) => (
        <div key={l.key} className={css.line}>{l.time && <span className={css.time}>{l.time}</span>}<span className={css[l.tone ?? "normal"]}>{mark(l.text, find)}</span></div>
      ))}
    </div>
  );
}
