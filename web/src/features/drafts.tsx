import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { Button, Notice } from "@/components";
import { drafts } from "@/lib/drafts";

/** Asks before the page is closed or reloaded, because that loses drafts. */
export function useLeaveWarning(on: boolean) {
  useEffect(() => {
    if (!on) return;
    const warn = (e: BeforeUnloadEvent) => e.preventDefault();
    addEventListener("beforeunload", warn);
    return () => removeEventListener("beforeunload", warn);
  }, [on]);
}

/** What a form holds. Give the component a new key when `basedOn` changes. `forget` is for changes that were saved. */
export function useDraft<T>(key: string, basedOn: string, start: T, same: (value: T) => boolean) {
  const [kept] = useState(() => drafts.get(key));
  const outdated = kept !== undefined && kept.basedOn !== basedOn;
  const [value, setValue] = useState<T>(kept && !outdated ? (kept.value as T) : start);
  const [lost, setLost] = useState(outdated);
  const edited = !same(value);
  useLeaveWarning(edited);
  useEffect(() => {
    if (outdated) drafts.delete(key);
  }, [key, outdated]);
  function set(next: T) {
    if (same(next)) drafts.delete(key);
    else drafts.set(key, { basedOn, value: next });
    setValue(next);
  }
  return {
    value, set, forget: () => void drafts.delete(key),
    notice: lost && <Notice tone="warn" title="Your unsaved changes were dropped" actions={<Button small onClick={() => setLost(false)}>OK</Button>}>Something else was saved here in the meantime. This is the newest version.</Notice>,
  };
}

const listeners = new Set<() => void>();
const listen = (l: () => void) => { listeners.add(l); return () => void listeners.delete(l); };
const tell = () => { for (const l of listeners) l(); };

/** What is filled in on a form for something new. It stays until the form is sent or canceled, also if the session runs out. Give the component a new key when `key` changes. */
export function useKept<T extends object>(key: string, begin: () => T) {
  const [start] = useState(begin);
  const read = () => (drafts.get(key)?.value as T | undefined) ?? start;
  const value = useSyncExternalStore(listen, read);
  const [returned, setReturned] = useState(() => drafts.has(key));
  const finished = useRef(false);
  // Only once the form is gone, because it would be empty for a moment otherwise.
  useEffect(() => () => { if (finished.current) drafts.delete(key); }, [key]);
  useLeaveWarning(value !== start);
  return {
    value,
    /** Also works after the person has left the form, for a file that took a while. */
    set: (change: Partial<T> | ((now: T) => Partial<T>)) => {
      const now = read();
      drafts.set(key, { basedOn: "", value: { ...now, ...(typeof change === "function" ? change(now) : change) } });
      tell();
    },
    /** For a form that was sent or canceled. */
    finish: () => { finished.current = true; },
    notice: returned && (
      <Notice title="What you entered before is still here" actions={<Button small onClick={() => { drafts.delete(key); setReturned(false); tell(); }}>Start over</Button>}>You left this form before it was finished.</Notice>
    ),
  };
}
