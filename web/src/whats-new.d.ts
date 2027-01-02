/** Made from docs/whats-new.md by whats-new.ts. The newest day comes first. */
declare module "virtual:whats-new" {
  export type Day = { date: string; changes: { name: string; text: string }[] };
  const days: Day[];
  export default days;
}
