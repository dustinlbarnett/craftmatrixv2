/** Files on the way to the page that uses them, from another page or from the device. An address cannot hold them. */
let files: File[] = [];
const listeners = new Set<() => void>();

export function hand(more: File[]) {
  files = [...files, ...more];
  for (const tell of listeners) tell();
}

/** Gives the files with these names to a page, now and as more come. Returns a function that ends it. */
export function receive(names: RegExp, give: (files: File[]) => void): () => void {
  const look = () => {
    const mine = files.filter((f) => names.test(f.name));
    if (mine.length === 0) return;
    files = files.filter((f) => !mine.includes(f));
    give(mine);
  };
  listeners.add(look);
  look();
  return () => void listeners.delete(look);
}
