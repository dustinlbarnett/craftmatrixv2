import { useEffect, useState } from "react";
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
