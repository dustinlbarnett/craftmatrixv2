import { useState } from "react";
import type { Schema } from "@/api";
import { Button, CheckboxField, EntryList, FieldRow, IconButton, NumberField, Row, SelectField, Stack, Text, TextField } from "@/components";
import { whyLocked, whyLockedBedrock } from "@/lib/settings";

type Settings = Schema["InstanceSettings"];
type Props = {
  value: Settings;
  onChange: (value: Settings) => void;
  kind: Schema["InstanceKind"];
  /** Bedrock has fewer settings, and other names for them. */
  bedrock?: boolean;
  /** An existing server cannot change what only affects new worlds. */
  deployed?: boolean;
};

const difficulties = [{ value: "peaceful", label: "Peaceful" }, { value: "easy", label: "Easy" }, { value: "normal", label: "Normal" }, { value: "hard", label: "Hard" }] as const;
const modes = [{ value: "survival", label: "Survival" }, { value: "creative", label: "Creative" }, { value: "adventure", label: "Adventure" }, { value: "spectator", label: "Spectator" }] as const;

/** The settings of a server or proxy, for its settings page, templates, deployment and import. */
export function GameFields({ value, onChange, kind, bedrock = false, deployed }: Props) {
  const set = (change: Settings) => onChange({ ...value, ...change });
  return (
    <Stack>
      <TextField label="Welcome message" value={value.motd ?? ""} onChange={(motd) => set({ motd })} maxLength={200} hint="Players see it in their server list" optional />
      <FieldRow>
        <NumberField label="Player limit" value={value.max_players ?? null} onChange={(n) => set({ max_players: n ?? undefined })} min={1} max={1000} optional />
        {kind === "server" && <NumberField label="View distance" unit="chunks" value={value.view_distance ?? null} onChange={(n) => set({ view_distance: n ?? undefined })} min={bedrock ? 5 : 3} max={32} optional />}
      </FieldRow>
      {kind === "server" && (
        <>
          <FieldRow>
            <SelectField label="Difficulty" value={value.difficulty ?? ""} onChange={(difficulty) => set({ difficulty: difficulty || undefined })} options={[...difficulties]} placeholder="Server default" />
            <SelectField label="Game mode" value={value.gamemode ?? ""} onChange={(gamemode) => set({ gamemode: gamemode || undefined })} options={modes.filter((m) => !bedrock || m.value !== "spectator")} placeholder="Server default" />
          </FieldRow>
          {!deployed && <TextField label="World seed" value={value.seed ?? ""} onChange={(seed) => set({ seed })} maxLength={64} hint="For a new world only. It cannot change later" optional />}
          {!bedrock && <CheckboxField label="Players can fight each other" checked={value.pvp ?? true} onChange={(pvp) => set({ pvp })} />}
          <CheckboxField label="Whitelist" hint="Only players on the whitelist can join" checked={value.whitelist_enabled ?? false} onChange={(whitelist_enabled) => set({ whitelist_enabled })} />
          {!bedrock && <CheckboxField label="Hardcore" hint="Players who die can only watch" checked={value.hardcore ?? false} onChange={(hardcore) => set({ hardcore })} />}
          {bedrock && <TextField label="Address for players" value={value.player_address ?? ""} onChange={(player_address) => set({ player_address: player_address.trim() })} maxLength={45} placeholder="203.0.113.7" mono optional
            hint="The IP address that players reach the host at. For players from the internet, it is the public address of your network. If it is empty, only players in the same network may get in" />}
          {bedrock && <CheckboxField label="Show on the local network" checked={value.lan_visible ?? false} onChange={(on) => set({ lan_visible: on || undefined })}
            hint="Xbox, PlayStation and Switch in the same network as the host then list the server by themselves. They cannot add one by its address" />}
          <Properties value={value.properties ?? {}} onChange={(properties) => set({ properties })} deployed={deployed ?? false} bedrock={bedrock} />
        </>
      )}
      {kind === "proxy" && <LanField checked={value.lan_visible ?? false} onChange={(on) => set({ lan_visible: on || undefined })} />}
    </Stack>
  );
}

/** Lets a proxy show itself, which only the Java edition listens for. */
export function LanField({ checked, onChange }: { checked: boolean; onChange: (on: boolean) => void }) {
  return <CheckboxField label="Show on the local network" checked={checked} onChange={onChange}
    hint="Minecraft: Java Edition on computers in the same network as the host then lists it by itself. Bedrock players have to add it by its address" />;
}

function Properties({ value, onChange, deployed, bedrock }: { value: Record<string, string>; onChange: (value: Record<string, string>) => void; deployed: boolean; bedrock: boolean }) {
  const [name, setName] = useState("");
  const [text, setText] = useState("");
  const problem = name ? (bedrock ? whyLockedBedrock : whyLocked)(name.trim(), deployed) : null;
  const names = Object.keys(value).sort();
  function add() {
    onChange({ ...value, [name.trim()]: text });
    setName("");
    setText("");
  }
  return (
    <Stack gap="tight">
      <Text strong>Other server.properties entries</Text>
      {names.length > 0 && (
        <EntryList label="Other entries" entries={names.map((n) => ({
          key: n,
          title: <Text mono>{`${n}=${value[n]}`}</Text>,
          end: <IconButton icon="close" label={`Remove ${n}`} onClick={() => onChange(Object.fromEntries(Object.entries(value).filter(([k]) => k !== n)))} />,
        }))} />
      )}
      <FieldRow>
        <TextField label="Entry" value={name} onChange={setName} placeholder={bedrock ? "allow-cheats" : "spawn-protection"} error={problem} mono />
        <TextField label="Value" value={text} onChange={setText} maxLength={1000} mono />
      </FieldRow>
      <Row><Button small icon="add" onClick={add} disabled={!name.trim() || problem !== null}>Add entry</Button></Row>
    </Stack>
  );
}
