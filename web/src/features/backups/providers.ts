import type { Schema } from "@/api/client";

type Provider = Schema["BackupStorageProvider"];
type Storage = Schema["BackupStorage"];

type Preset = {
  name: string;
  /** The address, with the region or the account in it. */
  endpoint: (place: string) => string;
  region?: { example: string; hint?: string };
  /** What the provider calls the two halves of the key. */
  key: string; secret: string;
};

const plain = { key: "Access key ID", secret: "Secret access key" };

/** `other` is any address, so it has no preset. */
export const presets: Record<Exclude<Provider, "other">, Preset> = {
  aws: { name: "Amazon S3", endpoint: (r) => `https://s3.${r}.amazonaws.com`, region: { example: "eu-central-1" }, ...plain },
  backblaze: {
    name: "Backblaze B2", endpoint: (r) => `https://s3.${r}.backblazeb2.com`, key: "keyID", secret: "applicationKey",
    region: { example: "us-west-004", hint: "The middle of the endpoint that Backblaze shows for the bucket, such as us-west-004" },
  },
  cloudflare: { name: "Cloudflare R2", endpoint: (account) => `https://${account}.r2.cloudflarestorage.com`, ...plain },
  wasabi: { name: "Wasabi", endpoint: (r) => `https://s3.${r}.wasabisys.com`, region: { example: "eu-central-2" }, ...plain },
  digitalocean: { name: "DigitalOcean Spaces", endpoint: (r) => `https://${r}.digitaloceanspaces.com`, region: { example: "fra1" }, ...plain },
};

export const providerName = (p: Provider) => (p === "other" ? "Other, with the S3 protocol" : presets[p].name);
export const providers = [...(Object.keys(presets) as Exclude<Provider, "other">[]), "other" as const];

/** What the person fills in. `place` is the region, or the account at Cloudflare. */
export type Address = { provider: Provider; place: string; endpoint: string; region: string };

export function toAddress(a: Address): Pick<Storage, "provider" | "endpoint" | "region"> {
  if (a.provider === "other") return { provider: "other", endpoint: a.endpoint.trim().replace(/\/+$/, ""), region: a.region.trim() };
  const place = a.place.trim().toLowerCase();
  return { provider: a.provider, endpoint: presets[a.provider].endpoint(place), region: presets[a.provider].region ? place : "auto" };
}

/** The reverse. An address that no preset makes is shown in full. */
export function fromAddress(s: Pick<Storage, "provider" | "endpoint" | "region">): Address {
  const whole: Address = { provider: "other", place: "", endpoint: s.endpoint, region: s.region };
  if (s.provider === "other") return whole;
  const place = presets[s.provider].region ? s.region : new URL(s.endpoint).hostname.replace(/\.r2\.cloudflarestorage\.com$/, "");
  const back = toAddress({ ...whole, provider: s.provider, place });
  return back.endpoint === s.endpoint && back.region === s.region ? { provider: s.provider, place, endpoint: "", region: "" } : whole;
}
