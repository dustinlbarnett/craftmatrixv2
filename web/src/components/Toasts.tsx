import { createContext, useCallback, useContext, useState, type ReactNode } from "react";
import { X } from "lucide-react";
import { LinkButton } from "./Button";
import { Notice } from "./Status";
import css from "./Toasts.module.css";

type Toast = { id: number; tone: "good" | "bad" | "info"; text: string; to?: string; link: string };
/** `to` is a page that says more, and `link` is the text of the button to it. */
type Say = (tone: Toast["tone"], text: string, to?: string, link?: string) => void;
const Context = createContext<Say>(() => {});
let last = 0;

/** Short messages that do not belong to one place on the page. */
export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const drop = useCallback((id: number) => setToasts((all) => all.filter((t) => t.id !== id)), []);
  const say = useCallback<Say>((tone, text, to, link = "See what happened") => {
    const id = ++last;
    setToasts((all) => [...all.slice(-3), { id, tone, text, to, link }]);
    setTimeout(() => drop(id), tone === "bad" ? 10_000 : 5_000);
  }, [drop]);
  return (
    <Context value={say}>
      {children}
      <div className={css.toasts}>
        {toasts.map((t) => (
          <div key={t.id} className={css.toast}>
            <Notice tone={t.tone} actions={<>{t.to && <LinkButton small to={t.to} onClick={() => drop(t.id)}>{t.link}</LinkButton>}<button type="button" className={css.close} aria-label="Dismiss" onClick={() => drop(t.id)}><X size={16} /></button></>}>{t.text}</Notice>
          </div>
        ))}
      </div>
    </Context>
  );
}

export const useToast = () => useContext(Context);
