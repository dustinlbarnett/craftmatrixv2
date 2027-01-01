import { useState } from "react";
import { FormActions, LinkButton, Section, SelectField, Stack } from "@/components";
import { nameOf, places, planetMinecraft, type Listed } from "./planet";

/** Leads there, straight to a category if one is chosen. */
export function PlanetMinecraftLink({ of }: { of: Listed }) {
  const [category, setCategory] = useState("");
  return (
    <Stack>
      <SelectField label="Category on Planet Minecraft" value={category} onChange={setCategory} placeholder="All categories" options={places[of].categories.map((c) => ({ value: c, label: nameOf(c) }))} />
      <FormActions><LinkButton to={planetMinecraft(of, category)}>Browse Planet Minecraft</LinkButton></FormActions>
    </Stack>
  );
}

/** The same as a section of its own. */
export function OnPlanetMinecraft({ of }: { of: Listed }) {
  const { what, then } = places[of];
  return <Section title={`${what[0]!.toUpperCase()}${what.slice(1)} on Planet Minecraft`} description={`The site opens in a new tab, and needs no key. ${then}`}><PlanetMinecraftLink of={of} /></Section>;
}
