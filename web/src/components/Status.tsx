import { CircleAlert, CircleCheck, CircleDashed, CircleSlash, Info, LoaderCircle, TriangleAlert } from "lucide-react";
import type { ReactNode } from "react";
import css from "./Status.module.css";

/** good: works. busy: changing. warn: needs a look. bad: broken. idle: off on purpose. unknown: cannot tell. */
export type Tone = "good" | "busy" | "warn" | "bad" | "idle" | "unknown";

const shapes = { good: CircleCheck, busy: LoaderCircle, warn: TriangleAlert, bad: CircleAlert, idle: CircleSlash, unknown: CircleDashed };

/** A state, told by icon and word as well as color. */
export function Status({ tone, children }: { tone: Tone; children: ReactNode }) {
  const Icon = shapes[tone];
  return <span className={`${css.status} ${css[tone]}`}><Icon size={15} aria-hidden="true" className={tone === "busy" ? css.turning : undefined} />{children}</span>;
}

export function Tag({ children }: { children: ReactNode }) {
  return <span className={css.tag}>{children}</span>;
}

const noticeIcons = { info: Info, good: CircleCheck, warn: TriangleAlert, bad: CircleAlert };

export function Notice({ tone = "info", title, actions, children }: { tone?: "info" | "good" | "warn" | "bad"; title?: string; actions?: ReactNode; children?: ReactNode }) {
  const Icon = noticeIcons[tone];
  return (
    <div className={`${css.notice} ${css[`notice-${tone}`]}`} role={tone === "bad" ? "alert" : "status"}>
      <Icon size={18} aria-hidden="true" className={css.noticeIcon} />
      <div className={css.noticeBody}>{title && <strong className={css.noticeTitle}>{title}</strong>}{children}</div>
      {actions && <div className={css.noticeActions}>{actions}</div>}
    </div>
  );
}

export function Loading({ label = "Loading" }: { label?: string }) {
  return <div className={css.loading} role="status"><LoaderCircle size={18} aria-hidden="true" className={css.turning} />{label}</div>;
}

export function EmptyState({ title, children, actions }: { title: string; children?: ReactNode; actions?: ReactNode }) {
  return (
    <div className={css.empty}>
      <p className={css.emptyTitle}>{title}</p>
      {children && <div className={css.emptyText}>{children}</div>}
      {actions && <div className={css.emptyActions}>{actions}</div>}
    </div>
  );
}
