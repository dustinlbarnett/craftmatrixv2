import { ChevronLeft } from "lucide-react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { Link, NavLink, useLocation } from "react-router";
import css from "./Layout.module.css";

type PageProps = {
  title: string;
  /** The page one level up. */
  parent?: { to: string; label: string };
  /** Shown beside the title, such as a status. */
  status?: ReactNode;
  description?: ReactNode;
  actions?: ReactNode;
  tabs?: { to: string; label: string; end?: boolean; /** Other pages that belong to the tab. */ also?: string[] }[];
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
      {tabs && <Tabs tabs={tabs} />}
      {children}
    </div>
  );
}

/** On a narrow screen this scrolls to the open tab, and fades where there are more. */
function Tabs({ tabs }: { tabs: NonNullable<PageProps["tabs"]> }) {
  const bar = useRef<HTMLElement>(null);
  const [more, setMore] = useState({ before: false, after: false });
  const { pathname } = useLocation();
  function look() {
    const el = bar.current;
    if (!el) return; // it can scroll as the page goes away
    const before = el.scrollLeft > 1;
    const after = el.scrollLeft + el.clientWidth < el.scrollWidth - 1;
    setMore((m) => (m.before === before && m.after === after ? m : { before, after }));
  }
  useEffect(() => {
    const el = bar.current!;
    const open = el.querySelector("[aria-current=page]")?.getBoundingClientRect();
    if (open) {
      const box = el.getBoundingClientRect();
      el.scrollLeft += open.left + open.width / 2 - (box.left + box.width / 2);
    }
    look();
    const sizes = new ResizeObserver(look);
    sizes.observe(el);
    return () => sizes.disconnect();
  }, [pathname, tabs.length]);
  return (
    <nav ref={bar} aria-label="Sections" className={`${css.tabs} ${more.before ? css.moreBefore : ""} ${more.after ? css.moreAfter : ""}`} onScroll={look}>
      {tabs.map((t) => t.also?.includes(pathname)
        ? <Link key={t.to} to={t.to} aria-current="page" className={css.tab}>{t.label}</Link>
        : <NavLink key={t.to} to={t.to} end={t.end} className={css.tab}>{t.label}</NavLink>)}
    </nav>
  );
}

type SectionProps = {
  title?: string;
  description?: ReactNode;
  actions?: ReactNode;
  /** Let a table or list reach the edges. */
  flush?: boolean;
  /** An address that ends in # and this opens the page here. */
  anchor?: string;
  children: ReactNode;
};

export function Section({ title, description, actions, flush, anchor, children }: SectionProps) {
  const box = useRef<HTMLElement>(null);
  const { hash, key } = useLocation();
  useEffect(() => {
    if (!anchor || hash !== `#${anchor}`) return;
    box.current!.scrollIntoView();
    box.current!.focus({ preventScroll: true });
  }, [anchor, hash, key]);
  return (
    <section ref={box} id={anchor} tabIndex={anchor ? -1 : undefined} className={css.section} aria-label={title}>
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
