import { Dialog as Radix } from "radix-ui";
import { Menu as MenuIcon, X } from "lucide-react";
import { useId, useState, type ReactNode } from "react";
import { Link, NavLink } from "react-router";
import { icons, type IconName } from "./icons";
import css from "./Shell.module.css";

export type NavItem = { to: string; label: string; icon: IconName; badge?: number; /** What the badge counts. */ badgeLabel?: string };
export type NavGroup = { label?: string; items: NavItem[] };

export function Brand() {
  return (
    <span className={css.brand}>
      <svg viewBox="0 0 14 14" width="22" height="22" aria-hidden="true">
        <path className={css.mark} d="M0 0h6.5v6.5H0zM7.5 7.5H14V14H7.5z" />
        <path className={css.markSoft} d="M7.5 0H14v6.5H7.5zM0 7.5h6.5V14H0z" />
      </svg>
      CraftMatrix
    </span>
  );
}

function Nav({ groups, onPick }: { groups: NavGroup[]; onPick?: () => void }) {
  return (
    <nav aria-label="Main" className={css.nav}>
      {groups.map((group, i) => (
        <div key={group.label ?? i} role="group" aria-label={group.label} className={css.group}>
          {group.label && <span className={css.groupLabel}>{group.label}</span>}
          {group.items.map((item) => {
            const Icon = icons[item.icon];
            return (
              <NavLink key={item.to} to={item.to} className={css.link} onClick={onPick}>
                <Icon size={17} aria-hidden="true" />
                {item.label}
                {!!item.badge && <span className={css.badge} title={`${item.badge} ${item.badgeLabel ?? "available"}`}>{item.badge}</span>}
              </NavLink>
            );
          })}
        </div>
      ))}
    </nav>
  );
}

function Account({ children, version, onPick }: { children: ReactNode; version?: string; onPick?: () => void }) {
  return (
    <div className={css.account}>
      {children}
      {version && <Link to="/about" className={css.version} onClick={onPick}>Version {version}</Link>}
    </div>
  );
}

/** A few choices side by side in the navigation, of which one is on. `label` says more than `text` and contains it. */
export function NavChoice<T extends string>({ label, value, onChange, options }: {
  label: string; value: T; onChange: (value: T) => void; options: { value: T; text: string; label: string; icon: IconName }[];
}) {
  const name = useId();
  return (
    <div role="radiogroup" aria-label={label} className={css.segments}>
      {options.map((o) => {
        const Icon = icons[o.icon];
        return (
          <label key={o.value} className={css.segment} title={o.label}>
            <input type="radio" name={name} value={o.value} checked={value === o.value} onChange={() => onChange(o.value)} aria-label={o.label} />
            <Icon size={15} aria-hidden="true" />
            {o.text}
          </label>
        );
      })}
    </div>
  );
}

/** The frame around every signed-in screen. The name leads to the home page, and the version leads to the page about it. */
export function AppShell(props: { nav: NavGroup[]; account: ReactNode; version?: string; notice?: ReactNode; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  return (
    <div className={css.shell}>
      <a className={css.skip} href="#content">Skip to content</a>
      <aside className={css.side}>
        <Link to="/" className={css.home}><Brand /></Link>
        <Nav groups={props.nav} />
        <Account version={props.version}>{props.account}</Account>
      </aside>
      <header className={css.top}>
        <Link to="/" className={css.home}><Brand /></Link>
        <Radix.Root open={open} onOpenChange={setOpen}>
          <Radix.Trigger className={css.menuButton} aria-label="Open menu"><MenuIcon size={20} /></Radix.Trigger>
          <Radix.Portal>
            <Radix.Overlay className={css.overlay} />
            <Radix.Content className={css.drawer} aria-describedby={undefined}>
              <Radix.Title className={css.hidden}>Menu</Radix.Title>
              <Radix.Close className={css.menuButton} aria-label="Close menu"><X size={20} /></Radix.Close>
              <Nav groups={props.nav} onPick={() => setOpen(false)} />
              <Account version={props.version} onPick={() => setOpen(false)}>{props.account}</Account>
            </Radix.Content>
          </Radix.Portal>
        </Radix.Root>
      </header>
      <main id="content" className={css.main} tabIndex={-1}>
        {props.notice && <div className={css.notice}>{props.notice}</div>}
        {props.children}
      </main>
    </div>
  );
}

/** One centered panel, for signing in and first setup. */
export function GateLayout({ title, description, children }: { title: string; description?: ReactNode; children: ReactNode }) {
  return (
    <div className={css.gate}>
      <div className={css.gateBand}><Brand /></div>
      <main className={css.gatePanel}>
        <h1 className={css.gateTitle}>{title}</h1>
        {description && <p className={css.gateText}>{description}</p>}
        {children}
      </main>
    </div>
  );
}
