/** Unsaved changes, which stay while the person looks at other screens. `basedOn` says which saved version they change. */
export const drafts = new Map<string, { basedOn: string; value: unknown }>();
