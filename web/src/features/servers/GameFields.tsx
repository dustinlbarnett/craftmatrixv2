import { useState } from "react";
import type { Schema } from "@/api";
import { Button, CheckboxField, EntryList, FieldRow, IconButton, NumberField, Row, SelectField, Stack, Text, TextField } from "@/components";
import { whyLocked } from "@/lib/settings";

type Settings = Schema["InstanceSettings"];
type Props = {
  value: Settings;
  onChange: (value: Settings) => void;
  kind: Schema["InstanceKind"];
  /** An existing server cannot change what only affects new worlds. */
  deployed?: boolean;
};

const difficulties = [{ value: "peaceful", label: "Peaceful" }, { value: "easy", label: "Easy" }, { value: "normal", label: "Normal" }, { value: "hard", label: "Hard" }] as const;
const modes = [{ value: "survival", label: "Survival" }, { value: "creative", label: "Creative" }, { value: "adventure", label: "Adventure" }, { value: "spectator", label: "Spectator" }] as const;

/** The settings of a server or proxy, for its settings page, templates, deployment and import. */
export function GameFields({ value, onChange, kind, deployed }: Props) {
  const set = (change: Settings) => onChange({ ...value, ...change });
  return (
    <Stack>
      <TextField label="Welcome message" value={value.motd ?? ""} onChange={(motd) => set({ motd })} maxLength={200} hint="Players see it in their server list" optional />
      <FieldRow>
        <NumberField label="Player limit" value={value.max_players ?? null} onChange={(n) => set({ max_players: n ?? undefined })} min={1} max={1000} optional />
        {kind === "server" && <NumberField label="View distance" unit="chunks" value={value.view_distance ?? null} onChange={(n) => set({ view_distance: n ?? undefined })} min={3} max={32} optional />}
      </FieldRow>
      {kind === "server" && (
        <>
          <FieldRow>
            <SelectField label="Difficulty" value={value.difficulty ?? ""} onChange={(difficulty) => set({ difficulty: difficulty || undefined })} options={[...difficulties]} placeholder="Server default" />
            <SelectField label="Game mode" value={value.gamemode ?? ""} onChange={(gamemode) => set({ gamemode: gamemode || undefined })} options={[...modes]} placeholder="Server default" />
          </FieldRow>
          {!deployed && <TextField label="World seed" value={value.seed ?? ""} onChange={(seed) => set({ seed })} maxLength={64} hint="For a new world only. It cannot change later" optional />}
          <CheckboxField label="Players can fight each other" checked={value.pvp ?? true} onChange={(pvp) => set({ pvp })} />
          <CheckboxField label="Whitelist" hint="Only players on the whitelist can join" checked={value.whitelist_enabled ?? false} onChange={(whitelist_enabled) => set({ whitelist_enabled })} />
          <CheckboxField label="Hardcore" hint="Players who die can only watch" checked={value.hardcore ?? false} onChange={(hardcore) => set({ hardcore })} />
          <Properties value={value.properties ?? {}} onChange={(properties) => set({ properties })} deployed={deployed ?? false} />
        </>
      )}
    </Stack>
  );
}

function Properties({ value, onChange, deployed }: { value: Record<string, string>; onChange: (value: Record<string, string>) => void; deployed: boolean }) {
  const [name, setName] = useState("");
  const [text, setText] = useState("");
  const problem = name ? whyLocked(name.trim(), deployed) : null;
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
        <TextField label="Entry" value={name} onChange={setName} placeholder="spawn-protection" error={problem} mono />
        <TextField label="Value" value={text} onChange={setText} maxLength={1000} mono />
      </FieldRow>
      <Row><Button small icon="add" onClick={add} disabled={!name.trim() || problem !== null}>Add entry</Button></Row>
    </Stack>
  );
}
