import type { ReactNode } from "react";
import { useEffect, useId, useRef, useState } from "react";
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

export type ConsoleLine = { key: string; time?: string; text: string; tone?: "normal" | "warn" | "bad" | "muted" | "sent" };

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

/** Console output. With `follow`, it stays at the newest line until the person scrolls up. It goes there when `jump` changes. */
export function ConsoleView({ label, lines, find, follow, jump, before, tall }: { label: string; lines: ConsoleLine[]; find?: string; follow?: boolean; jump?: number; before?: ReactNode; tall?: boolean }) {
  const box = useRef<HTMLDivElement>(null);
  const atEnd = useRef(true);
  useEffect(() => { atEnd.current = true; }, [jump]); // before the next effect, which then scrolls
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

/** Where commands for a console are typed. The arrow keys bring back earlier ones. */
export function CommandLine({ label, hint, busy, disabled, maxLength, answer, onSend }: {
  label: string; hint?: string; busy?: boolean; disabled?: boolean; maxLength?: number;
  /** What came back last, for people who do not see the console. */
  answer?: string; onSend: (command: string) => void;
}) {
  const id = useId();
  const [text, setText] = useState("");
  const [sent, setSent] = useState<string[]>([]);
  const [back, setBack] = useState(0); // how many commands ago, and 0 for a new one
  function send() {
    const command = text.trim();
    if (!command || busy || disabled) return;
    onSend(command);
    setSent((all) => [...all.filter((c) => c !== command), command].slice(-50));
    setText("");
    setBack(0);
  }
  function recall(steps: number) {
    const to = Math.min(Math.max(back + steps, 0), sent.length);
    setBack(to);
    setText(sent[sent.length - to] ?? "");
  }
  return (
    <form className={css.command} onSubmit={(e) => { e.preventDefault(); send(); }}>
      <label htmlFor={id}>{label}</label>
      <div className={css.commandRow}>
        <input id={id} type="text" value={text} onChange={(e) => { setText(e.target.value); setBack(0); }} disabled={disabled} maxLength={maxLength}
          autoComplete="off" autoCapitalize="none" autoCorrect="off" spellCheck={false} enterKeyHint="send" aria-describedby={hint ? `${id}-hint` : undefined}
          onKeyDown={(e) => {
            if ((e.key !== "ArrowUp" && e.key !== "ArrowDown") || sent.length === 0) return;
            e.preventDefault();
            recall(e.key === "ArrowUp" ? 1 : -1);
          }} />
        <Button submit kind="primary" busy={busy} disabled={disabled}>Send</Button>
      </div>
      {hint && <div id={`${id}-hint`} className={css.commandHint}>{hint}</div>}
      <div role="status" className={css.unseen}>{answer}</div>
    </form>
  );
}
