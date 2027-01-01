import { useState } from "react";
import { api, call, type Schema } from "@/api";
import { TextField } from "@/components";
import { useAddress } from "@/lib/address";
import { isRelease } from "@/lib/version";
import { ProjectSearch } from "../plugins/FindPlugins";
import type { Kind } from "./sections";

type Listed = Exclude<Schema["ProjectKind"], Kind>;

/** Those for Bedrock have versions that people would not know. */
const words: Record<Listed, { kind: string; java?: boolean }> = {
  shader: { kind: "shader", java: true },
  customization: { kind: "customization", java: true },
  mod_addon: { kind: "mod add-on", java: true },
  bedrock_world: { kind: "Bedrock world" },
  bedrock_resource_pack: { kind: "Bedrock texture pack" },
  bedrock_script: { kind: "Bedrock script" },
  bedrock_skin: { kind: "Bedrock skin" },
};

/** Finds what no server takes from here. Each project leads to its own page. */
export function Listings({ kind }: { kind: Listed }) {
  const { kind: word, java } = words[kind];
  const [{ version: sent }, setAsked] = useAddress({ version: "" });
  const setSent = (v: string) => setAsked({ version: v });
  const [version, setVersion] = useState(sent);
  const wrong = version.trim() !== "" && !isRelease(version.trim());
  return (
    <ProjectSearch kind={word} of={kind} description="Pick one, and download it from its own page."
      sources={kind === "shader" ? ["modrinth", "curseforge"] : ["curseforge"]} name={["browse", kind, sent]}
      ask={(query) => call(api.GET("/projects", { params: { query: { kind, minecraft_version: sent || undefined, ...query } } }))}
      filtered={sent !== ""} invalid={wrong} onSend={() => setSent(version.trim())}
      filters={java && <TextField label="Minecraft version" value={version} onChange={(v) => { setVersion(v); if (!v) setSent(""); }} placeholder="Any" maxLength={20} error={wrong ? "Write it like 1.21.1" : null} />} />
  );
}
