import css from "./Changes.module.css";

/** What changed on one day. */
export function Changes({ title, changes }: { title: string; changes: { name: string; text: string }[] }) {
  return (
    <section>
      <h3 className={css.title}>{title}</h3>
      <dl className={css.list}>{changes.map((c) => <div key={c.name}><dt>{c.name}</dt><dd>{c.text}</dd></div>)}</dl>
    </section>
  );
}
