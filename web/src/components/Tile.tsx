import { CircleCheck, Info, TriangleAlert } from "lucide-react";
import { useState, type ReactNode } from "react";
import { TextLink } from "./Text";
import css from "./Tile.module.css";

/** Things to pick from by their looks, such as plugins. */
export function TileGrid({ label, children }: { label: string; children: ReactNode }) {
  return <ul className={css.grid} aria-label={label}>{children}</ul>;
}

type TileProps = { title: string; to: string; /** Shows the first letter without one. */ picture: string | null; subtitle?: ReactNode; text: string; facts: ReactNode[]; /** Something to know before choosing it. */ mark?: { tone: "good" | "info" | "warn"; text: string }; action?: ReactNode };

const markIcons = { good: CircleCheck, info: Info, warn: TriangleAlert };

export function Tile({ title, to, picture, subtitle, text, facts, mark, action }: TileProps) {
  const Icon = mark && markIcons[mark.tone];
  return (
    <li className={css.tile}>
      <Picture key={picture} url={picture} letter={title.slice(0, 1)} />
      <div className={css.name}>
        <h3 className={css.title}><TextLink to={to}>{title}</TextLink></h3>
        <div className={css.muted}>{subtitle}</div>
      </div>
      <p className={css.text}>{text}</p>
      {mark && Icon && <p className={`${css.mark} ${css[mark.tone]}`}><Icon size={16} aria-hidden="true" />{mark.text}</p>}
      <div className={css.foot}><div className={css.muted}>{facts.map((f, i) => <div key={i}>{f}</div>)}</div>{action}</div>
    </li>
  );
}

/** What was picked, at the top of the page that goes on with it. */
export function Picked({ title, to, picture, text }: { title: string; to: string; picture: string | null; text?: ReactNode }) {
  return (
    <div className={css.picked}>
      <Picture key={picture} url={picture} letter={title.slice(0, 1)} />
      <div><strong className={css.title}><TextLink to={to}>{title}</TextLink></strong>{text && <div className={css.muted}>{text}</div>}</div>
    </div>
  );
}

/** Only decorates, because the title is next to it. */
function Picture({ url, letter }: { url: string | null; letter: string }) {
  const [broken, setBroken] = useState(false);
  return url && !broken
    ? <img className={css.picture} src={url} alt="" loading="lazy" decoding="async" onError={() => setBroken(true)} />
    : <span className={css.letter} aria-hidden>{letter}</span>;
}
