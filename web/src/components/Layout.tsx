import { ChevronLeft } from "lucide-react";
import { useEffect, type ReactNode } from "react";
import { Link, NavLink } from "react-router";
import css from "./Layout.module.css";

type PageProps = {
  title: string;
  /** The page one level up. */
  parent?: { to: string; label: string };
  /** Shown beside the title, such as a status. */
  status?: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  tabs?: { to: string; label: string; end?: boolean }[];
  children: ReactNode;
};

export function Page({ title, parent, status, description, actions, tabs, children }: PageProps) {
  useEffect(() => {
    document.title = `${title} - CraftMatrix`;
  }, [title]);
  return (
    <div className={css.page}>
      <header className={css.header}>
        <div className={css.heading}>
          {parent && (
            <Link to={parent.to} className={css.parent}><ChevronLeft size={15} aria-hidden="true" />{parent.label}</Link>
          )}
          <div className={css.titleRow}><h1 className={css.title}>{title}</h1>{status}</div>
          {description && <div className={css.description}>{description}</div>}
        </div>
        {actions && <div className={css.actions}>{actions}</div>}
      </header>
      {tabs && (
        <nav aria-label="Sections" className={css.tabs}>
          {tabs.map((t) => <NavLink key={t.to} to={t.to} end={t.end} className={css.tab}>{t.label}</NavLink>)}
        </nav>
      )}
      {children}
    </div>
  );
}

type SectionProps = {
  title?: string;
  description?: ReactNode;
  actions?: ReactNode;
  /** Let a table or list reach the edges. */
  flush?: boolean;
  children: ReactNode;
};

export function Section({ title, description, actions, flush, children }: SectionProps) {
  return (
    <section className={css.section} aria-label={title}>
      {(title || actions) && (
        <div className={css.sectionHeader}>
          <div>
            {title && <h2 className={css.sectionTitle}>{title}</h2>}
            {description && <p className={css.sectionText}>{description}</p>}
          </div>
          {actions && <div className={css.actions}>{actions}</div>}
        </div>
      )}
      <div className={flush ? css.flush : css.body}>{children}</div>
    </section>
  );
}

export function Stack({ gap = "normal", children }: { gap?: "none" | "tight" | "normal" | "loose"; children: ReactNode }) {
  return <div className={`${css.stack} ${css[gap]}`}>{children}</div>;
}

/** The usual space around something inside a flush section. */
export function Inset({ children }: { children: ReactNode }) {
  return <div className={css.inset}>{children}</div>;
}

export function Row({ spread, children }: { spread?: boolean; children: ReactNode }) {
  return <div className={`${css.row} ${spread ? css.spread : ""}`}>{children}</div>;
}

/** Equal columns that wrap when they get narrower than `min`. */
export function Columns({ min = "normal", children }: { min?: "narrow" | "normal" | "wide"; children: ReactNode }) {
  return <div className={`${css.columns} ${css[`min-${min}`]}`}>{children}</div>;
}

/** Main content with a narrower column beside it. */
export function Split({ children, aside }: { children: ReactNode; aside: ReactNode }) {
  return <div className={css.split}><div className={css.splitMain}>{children}</div><div className={css.splitMain}>{aside}</div></div>;
}
