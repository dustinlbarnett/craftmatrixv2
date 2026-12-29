import { useQuery } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { queries, type Schema } from "@/api";
import { FormActions, LinkButton, SelectField, Stack, Text, TextLink } from "@/components";
import { sourceNames } from "./sources";

type Source = Schema["PluginSourceName"];
export type ContentKind = Schema["ContentKind"];
export type Category = Schema["ProjectCategory"];

/** Where CurseForge has each kind. It has no servers. */
const places: Record<Exclude<ContentKind, "server">, string> = {
  plugin: "minecraft/search?class=bukkit-plugins", mod: "minecraft/search?class=mc-mods", modpack: "minecraft/search?class=modpacks", data_pack: "minecraft/search?class=data-packs",
  resource_pack: "minecraft/search?class=texture-packs", shader: "minecraft/search?class=shaders", customization: "minecraft/search?class=customization", mod_addon: "minecraft/search?class=mc-addons",
  world: "minecraft/worlds", addon: "minecraft-bedrock/addons", bedrock_world: "minecraft-bedrock/search?class=maps",
  bedrock_resource_pack: "minecraft-bedrock/search?class=texture-packs", bedrock_script: "minecraft-bedrock/search?class=scripts", bedrock_skin: "minecraft-bedrock/search?class=skins",
};
/** Where to look on CurseForge itself, which needs no key. */
export const onCurseForge = (of: Exclude<ContentKind, "server">, category?: Category) => category?.curseforge_url ?? `https://www.curseforge.com/${places[of]}`;

/** The categories that some of these sites have. */
export function useCategories(of: ContentKind, sources: Source[]): Category[] {
  const all = useQuery(queries.projectCategories(of)).data ?? [];
  return all.filter((c) => c.sources.some((s) => sources.includes(s)));
}

/** The site to ask: the chosen one, or the only one that has the category. */
export function sourceFor(chosen: Source | "", category: Category | undefined, sources: Source[]): Source | "" {
  if (chosen) return chosen;
  const having = sources.filter((s) => category?.sources.includes(s));
  return having.length === 1 ? having[0]! : "";
}

export function CategoryField({ label = "Category", categories, value, onChange }: { label?: string; categories: Category[]; value: string; onChange: (id: string) => void }) {
  return (
    <SelectField label={label} value={value} onChange={onChange} placeholder="All categories"
      options={categories.map((c) => ({ value: c.id, label: c.name, group: c.group ?? undefined }))} />
  );
}

/** Says which sites were left out, because they have nothing like the category. */
export function WithoutCategory({ sources }: { sources: Source[] }) {
  if (sources.length === 0) return null;
  return <Text tone="muted" size="small">{`${sources.map((s) => sourceNames[s]).join(" and ")} ${sources.length === 1 ? "has" : "have"} no such category.`}</Text>;
}

/** For whoever has no key: the same category on CurseForge itself. */
export function SameOnCurseForge({ category }: { category?: Category }) {
  if (!category?.curseforge_url) return null;
  return <Text size="small"><TextLink to={category.curseforge_url}>{`Open ${category.name} on CurseForge`}</TextLink></Text>;
}

/** Leads to CurseForge, straight to a category if one is chosen. */
export function CurseForgeLink({ of, children }: { of: "world" | "addon"; children?: ReactNode }) {
  const categories = useCategories(of, ["curseforge"]);
  const [chosen, setChosen] = useState("");
  return (
    <Stack>
      <CategoryField label="Category on CurseForge" categories={categories} value={chosen} onChange={setChosen} />
      <FormActions>
        {children}
        <LinkButton to={onCurseForge(of, categories.find((c) => c.id === chosen))} kind="primary">Browse CurseForge</LinkButton>
      </FormActions>
    </Stack>
  );
}
