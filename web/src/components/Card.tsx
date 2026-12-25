import type { ReactNode } from "react";
import { Link } from "react-router";
import css from "./Card.module.css";

/** One item of a set, such as a host. The title leads to its page. */
export function Card({ title, to, status, subtitle, children }: { title: string; to: string; status?: ReactNode; subtitle?: ReactNode; children: ReactNode }) {
  return (
    <article className={css.card} aria-label={title}>
      <header className={css.header}><h2 className={css.title}><Link to={to}>{title}</Link></h2>{status}</header>
      {subtitle && <div className={css.subtitle}>{subtitle}</div>}
      <div className={css.body}>{children}</div>
    </article>
  );
}
