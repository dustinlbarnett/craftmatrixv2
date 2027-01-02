import { ChevronRight } from "lucide-react";
import { Link } from "react-router";
import css from "./Stats.module.css";

export type Stat = {
  label: string;
  /** The page with the details. */
  to: string;
  /** Left out while it is not known. */
  value?: string;
  note: string;
  /** warn: the note names something that needs a look. */
  tone?: "normal" | "warn";
};

/** The most important numbers, each leading to its page. */
export function Stats({ label, stats }: { label: string; stats: Stat[] }) {
  return (
    <ul className={css.stats} aria-label={label}>
      {stats.map((s) => (
        <li key={s.label}>
          <Link to={s.to} className={css.stat}>
            <span className={css.label}>{s.label}<ChevronRight size={15} aria-hidden="true" /></span>{" "}
            <span className={css.value}>{s.value ?? "-"}</span>{" "}
            <span className={s.tone === "warn" ? css.warn : css.note}>{s.note}</span>
          </Link>
        </li>
      ))}
    </ul>
  );
}
