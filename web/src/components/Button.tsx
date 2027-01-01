import { DropdownMenu } from "radix-ui";
import type { ReactNode } from "react";
import { Link } from "react-router";
import { icons, type IconName } from "./icons";
import css from "./Button.module.css";

type Look = {
  /** primary: the main step. danger: loses data or stops players. quiet: least important. */
  kind?: "primary" | "normal" | "danger" | "quiet";
  small?: boolean;
  icon?: IconName;
};

function classes({ kind = "normal", small }: Look) {
  return `${css.button} ${css[kind]} ${small ? css.small : ""}`;
}

type ButtonProps = Look & {
  children: ReactNode;
  onClick?: () => void;
  submit?: boolean;
  disabled?: boolean;
  /** The action is under way. */
  busy?: boolean;
  /** Says more than the text, for example which row a button belongs to. */
  label?: string;
};

export function Button({ children, onClick, submit, disabled, busy, icon, label, ...look }: ButtonProps) {
  const Icon = icon && icons[icon];
  return (
    <button type={submit ? "submit" : "button"} className={classes(look)} onClick={onClick} disabled={disabled || busy} aria-busy={busy || undefined} aria-label={label}>
      {busy ? <span className={css.spinner} aria-hidden="true" /> : Icon && <Icon size={16} aria-hidden="true" />}
      {children}
    </button>
  );
}

export function LinkButton({ to, icon, children, download, label, onClick, state, ...look }: Look & { to: string; children: ReactNode; onClick?: () => void; /** For the page that it opens. */ state?: unknown; download?: boolean; /** Says more than the text, for screen readers. */ label?: string }) {
  const Icon = icon && icons[icon];
  const content = <>{Icon && <Icon size={16} aria-hidden="true" />}{children}</>;
  if (/^https?:/.test(to)) return <a href={to} target="_blank" rel="noreferrer" aria-label={label} className={classes(look)}>{content}</a>;
  return download
    ? <a href={to} download aria-label={label} className={classes(look)}>{content}</a>
    : <Link to={to} aria-label={label} className={classes(look)} onClick={onClick} state={state}>{content}</Link>;
}

export function IconButton({ icon, label, onClick, disabled }: { icon: IconName; label: string; onClick?: () => void; disabled?: boolean }) {
  const Icon = icons[icon];
  return <button type="button" className={css.icon} aria-label={label} title={label} onClick={onClick} disabled={disabled}><Icon size={17} aria-hidden="true" /></button>;
}

export type MenuItem = { label: string; icon?: IconName; danger?: boolean; disabled?: boolean; onSelect: () => void } | "separator";

/** A small mark that leads to more about it. */
export function IconLink({ icon, label, to }: { icon: IconName; label: string; to: string }) {
  const Icon = icons[icon];
  return <Link className={css.mark} to={to} aria-label={label} title={label}><Icon size={17} aria-hidden="true" /></Link>;
}

/** A button that opens a list of actions. Without `text`, it is a small "more" button. */
export function Menu({ label, text, icon = "more", items, onNav }: { label: string; text?: ReactNode; icon?: IconName; items: MenuItem[]; onNav?: boolean }) {
  const Icon = icons[icon];
  return (
    <DropdownMenu.Root>
      <DropdownMenu.Trigger className={text ? (onNav ? css.navTrigger : classes({})) : css.icon} aria-label={label}>
        <Icon size={17} aria-hidden="true" />{text}
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content className={css.menu} align="end" sideOffset={6} collisionPadding={8}>
          {items.map((item, i) => {
            if (item === "separator") return <DropdownMenu.Separator key={i} className={css.separator} />;
            const ItemIcon = item.icon && icons[item.icon];
            return (
              <DropdownMenu.Item key={item.label} disabled={item.disabled} onSelect={item.onSelect} className={`${css.item} ${item.danger ? css.itemDanger : ""}`}>
                {ItemIcon && <ItemIcon size={16} aria-hidden="true" />}{item.label}
              </DropdownMenu.Item>
            );
          })}
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  );
}
