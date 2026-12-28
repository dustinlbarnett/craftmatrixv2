import type { ReactNode } from "react";
import { CornerDownRight } from "lucide-react";
import css from "./Data.module.css";

export type Column<T> = {
  header: string;
  /** Numbers line up at the end of the cell. */
  numeric?: boolean;
  /** For a column of buttons. The header is read out but not shown. */
  actions?: boolean;
  /** Left out of the cards on a narrow screen. */
  wideOnly?: boolean;
  cell: (row: T) => ReactNode;
};

type TableProps<T> = {
  /** What the table lists, for screen readers. */
  label: string;
  columns: Column<T>[];
  rows: T[];
  rowKey: (row: T) => string | number;
  /** Rows that belong to the row above them. */
  nested?: (row: T) => boolean;
  empty?: ReactNode;
  /** Puts the values of a card side by side on a narrow screen, for long lists. */
  dense?: boolean;
  /** Lets the person tick rows. */
  select?: {
    selected: ReadonlySet<string | number>;
    onChange: (selected: Set<string | number>) => void;
    /** What a row is called, for screen readers. */
    name: (row: T) => string;
    allowed: (row: T) => boolean;
  };
};

/** A table that becomes a list of labelled cards on a narrow screen. */
export function DataTable<T>({ label, columns, rows, rowKey, nested, empty, dense, select }: TableProps<T>) {
  if (rows.length === 0 && empty) return <>{empty}</>;
  const free = select ? rows.filter(select.allowed).map(rowKey) : [];
  const all = free.length > 0 && free.every((k) => select?.selected.has(k));
  const some = free.some((k) => select?.selected.has(k));
  function tick(key: string | number, on: boolean) {
    const next = new Set(select!.selected);
    if (on) next.add(key);
    else next.delete(key);
    select!.onChange(next);
  }
  return (
    <div className={css.scroll}>
      <table className={`${css.table} ${select ? css.selectable : ""} ${dense ? css.dense : ""}`} aria-label={label}>
        <thead>
          <tr>
            {select && (
              <th scope="col" className={css.tick}>
                <input type="checkbox" aria-label="Select all" checked={all} disabled={free.length === 0} ref={(box) => { if (box) box.indeterminate = some && !all; }} onChange={() => select.onChange(new Set(all ? [] : free))} />
              </th>
            )}
            {columns.map((c) => <th key={c.header} scope="col" className={c.numeric ? css.numeric : undefined}>{c.actions ? <span className={css.hidden}>{c.header}</span> : c.header}</th>)}
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => {
            const inner = nested?.(row);
            const key = rowKey(row);
            return (
              <tr key={key}>
                {select && (
                  <td className={css.tick}>
                    {select.allowed(row) && <input type="checkbox" aria-label={`Select ${select.name(row)}`} checked={select.selected.has(key)} onChange={(e) => tick(key, e.target.checked)} />}
                  </td>
                )}
                {columns.map((c, i) => (
                  <td key={c.header} data-label={c.actions ? undefined : c.header} className={[c.actions ? css.actions : c.numeric && css.numeric, c.wideOnly && css.wideOnly].filter(Boolean).join(" ") || undefined}>
                    {i === 0 && inner ? <div className={css.nested}><CornerDownRight size={15} aria-hidden="true" /><div>{c.cell(row)}</div></div> : c.cell(row)}
                  </td>
                ))}
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

/** Names with values. */
export function Facts({ items, columns }: { items: { label: string; value: ReactNode }[]; columns?: boolean }) {
  return <dl className={columns ? css.factColumns : css.facts}>{items.map((f) => <div key={f.label}><dt>{f.label}</dt><dd>{f.value}</dd></div>)}</dl>;
}

type MeterProps = {
  label: string;
  value: number;
  max: number | null;
  /** The value in words, such as "1.9 of 4 GB". */
  text: string;
  /** Share from which the bar warns. */
  warnAt?: number;
  small?: boolean;
};

export function Meter({ label, value, max, text, warnAt, small }: MeterProps) {
  const share = max ? Math.min(1, value / max) : 0;
  const warn = warnAt !== undefined && share >= warnAt;
  return (
    <div className={small ? css.meterSmall : css.meter}>
      <div className={css.meterText}>{!small && <span>{label}</span>}<span className={css.meterValue}>{text}{warn && !small && " (high)"}</span></div>
      {max !== null && (
        <div className={css.track} role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={max} aria-valuenow={Math.min(value, max)} aria-valuetext={text}>
          <div className={warn ? css.fillWarn : css.fill} style={{ width: `${share * 100}%` }} />
        </div>
      )}
    </div>
  );
}

export type Part = { key: string; label: string; value: number; text: string };

/** What takes up a whole, as one bar with a named key. The rest is free. */
export function PartsBar({ label, parts, total, free }: { label: string; parts: Part[]; total: number; free: string }) {
  const shown = parts.length > 6 ? [...parts.slice(0, 5), fold(parts.slice(5))] : parts;
  return (
    <figure className={css.parts} aria-label={label}>
      <div className={css.partsTrack} aria-hidden="true">
        {shown.map((p, i) => <div key={p.key} className={`${css.part} ${css[`data-${i + 1}`]}`} style={{ width: `${(p.value / total) * 100}%` }} title={`${p.label}: ${p.text}`} />)}
      </div>
      <ul className={css.key}>
        {shown.map((p, i) => <li key={p.key}><span className={`${css.swatch} ${css[`data-${i + 1}`]}`} aria-hidden="true" />{p.label}<span className={css.keyValue}>{p.text}</span></li>)}
        <li><span className={`${css.swatch} ${css.free}`} aria-hidden="true" />Free<span className={css.keyValue}>{free}</span></li>
      </ul>
    </figure>
  );
}

function fold(rest: Part[]): Part {
  return { key: "rest", label: `${rest.length} more`, value: rest.reduce((n, p) => n + p.value, 0), text: "" };
}

export function Progress({ label, value }: { label: string; value: number }) {
  return (
    <div className={css.meter}>
      <div className={css.meterText}><span>{label}</span><span className={css.meterValue}>{Math.round(value)}%</span></div>
      <div className={css.track} role="progressbar" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(value)}><div className={css.fill} style={{ width: `${value}%` }} /></div>
    </div>
  );
}

/** Short entries, each with something at the end such as a status or a button. */
export function EntryList({ label, entries, ordered }: { label: string; ordered?: boolean; entries: { key: string; title: ReactNode; note?: ReactNode; end?: ReactNode }[] }) {
  const Tag = ordered ? "ol" : "ul";
  return (
    <Tag className={css.entries} aria-label={label}>
      {entries.map((e, i) => (
        <li key={e.key}>
          {ordered && <span className={css.place}>{i + 1}</span>}
          <div className={css.entryText}><div>{e.title}</div>{e.note && <div className={css.entryNote}>{e.note}</div>}</div>
          {e.end && <div className={css.entryEnd}>{e.end}</div>}
        </li>
      ))}
    </Tag>
  );
}
