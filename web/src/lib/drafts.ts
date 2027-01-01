/** Unsaved changes, which stay while the person looks at other screens. `basedOn` says which saved version they change. */
export const drafts = new Map<string, { basedOn: string; value: unknown }>();

let owner: string | null = null;
/** Drafts outlive a session that ran out, but only for the same person. Returns whether someone else has signed in. */
export function draftsOf(username: string): boolean {
  const changed = owner !== null && owner !== username;
  if (changed) drafts.clear();
  owner = username;
  return changed;
}
