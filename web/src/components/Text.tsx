import type { ReactNode } from "react";
import { Link } from "react-router";
import { ago, when } from "@/lib/format";
import css from "./Text.module.css";

type TextProps = {
  tone?: "normal" | "muted" | "bad" | "good" | "warn";
  size?: "small" | "body" | "large" | "figure";
  strong?: boolean;
  mono?: boolean;
  block?: boolean;
  children: ReactNode;
};

export function Text({ tone = "normal", size = "body", strong, mono, block, children }: TextProps) {
  const cls = [css[tone], css[size], strong && css.strong, mono && css.mono].filter(Boolean).join(" ");
  return block ? <p className={cls}>{children}</p> : <span className={cls}>{children}</span>;
}

/** Other sites and pages outside the console, such as /guide.html, open in a new tab. */
export function TextLink({ to, children }: { to: string; children: ReactNode }) {
  const outside = /^https?:|\.html(#|$)/.test(to);
  return outside
    ? <a className={css.link} href={to} target="_blank" rel="noreferrer">{children}</a>
    : <Link className={css.link} to={to}>{children}</Link>;
}

/** A moment, as "5 minutes ago" with the full time on hover. */
export function Time({ value, exact }: { value: string | null | undefined; exact?: boolean }) {
  if (!value) return <span className={css.muted}>Never</span>;
  return <time dateTime={value} title={when(value)}>{exact ? when(value) : ago(value)}</time>;
}

export function List({ items, ordered }: { items: ReactNode[]; ordered?: boolean }) {
  const Tag = ordered ? "ol" : "ul";
  return <Tag className={ordered ? css.ordered : css.list}>{items.map((item, i) => <li key={i}>{item}</li>)}</Tag>;
}
