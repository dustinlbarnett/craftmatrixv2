import { useState } from "react";
import type { Schema } from "@/api";
import { useMay } from "@/app/session";
import { Button, EntryList, LinkButton, Notice } from "@/components";
import { count } from "@/lib/format";
import { can, StopDialog } from "../servers/ServerActions";
import { softwareNames } from "../words";
import { useNews } from "./news";
import { VersionDialog } from "./VersionDialog";

/** What is out of date on a server, with the way to update each. */
export function UpdateNotice({ instance: i }: { instance: Schema["Instance"] }) {
  const news = useNews(i.id);
  const operator = useMay("operator", i.id);
  const admin = useMay("admin", i.id);
  const [ask, setAsk] = useState<"restart" | "version" | null>(null);
  if (!news) return null;
  const word = i.software === "fabric" || i.software === "forge" ? "mod" : "plugin";
  const entries = [
    ...(news.minecraft_version ? [{
      key: "version", title: `Minecraft ${news.minecraft_version}`, note: `The server runs ${i.minecraft_version}`,
      end: admin && <Button small label="Change version of Minecraft" disabled={i.active_job_id !== null} onClick={() => setAsk("version")}>Change version</Button>,
    }] : []),
    ...(news.modpack ? [{
      key: "modpack", title: `Version ${news.modpack.version_name} of the modpack`, note: "Players have to update the pack in their game too",
      end: admin && <LinkButton small to={`/servers/${i.id}/modpack`}>Update modpack</LinkButton>,
    }] : []),
    ...(news.software ? [{
      key: "software", title: `${softwareNames[i.software]} ${news.software.latest}`, note: `Has ${news.software.current}. The next ${i.state === "stopped" ? "start" : "restart"} installs the new one.`,
      end: operator && can("restart", i) && <Button small label={`Restart to update ${softwareNames[i.software]}`} onClick={() => setAsk("restart")}>Restart to update</Button>,
    }] : []),
    ...(news.plugins > 0 ? [{
      key: "plugins", title: `${count(news.plugins, word)} with an update`,
      end: <LinkButton small to={`/servers/${i.id}/plugins`}>{word === "mod" ? "Open mods" : "Open plugins"}</LinkButton>,
    }] : []),
  ];
  return (
    <>
      <Notice tone="warn" title="Updates are available"><EntryList label="Available updates" entries={entries} /></Notice>
      {ask === "restart" && <StopDialog instance={i} restart onClose={() => setAsk(null)} />}
      {ask === "version" && <VersionDialog instance={i} onClose={() => setAsk(null)} />}
    </>
  );
}
