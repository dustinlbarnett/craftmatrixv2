import { lazy, type ComponentType, type ReactNode } from "react";
import { Navigate, Route, useLocation } from "react-router";
import type { Schema } from "@/api";
import type { NavGroup, NavItem } from "@/components";
import { ServerOverview } from "@/features/servers/ServerOverview";
import { ServerPage } from "@/features/servers/ServerPage";
import { ServersPage } from "@/features/servers/ServersPage";

type Role = Schema["ServerRole"];
/** The lowest role that can open a screen. With `servers`, one on a single server will do, and a viewer needs none because the lists are empty then. */
export type Needs = { role?: Role; servers?: true };

/** Loads a screen when it is first opened. */
function later<K extends string>(load: () => Promise<Record<K, ComponentType>>, name: K): ReactNode {
  const Screen = lazy(async () => ({ default: (await load())[name] as ComponentType }));
  return <Screen />;
}

function Moved() {
  const { pathname, search } = useLocation();
  return <Navigate to={`/browse${pathname}${search}`} replace />;
}

export const navigation: (Omit<NavGroup, "items"> & { items: (NavItem & Needs & { /** For those who only have single servers. */ shortLabel?: string })[] })[] = [
  {
    items: [
      { to: "/servers", label: "Servers", icon: "servers", servers: true },
      { to: "/browse", label: "Browse", icon: "browse", role: "admin" },
      { to: "/hosts", label: "Hosts", icon: "hosts" },
      { to: "/alerts", label: "Alerts", icon: "alerts", servers: true },
      { to: "/updates", label: "Updates", icon: "updates", servers: true },
    ],
  },
  {
    label: "Manage",
    items: [
      { to: "/groups", label: "Groups and schedules", shortLabel: "Schedules", icon: "schedules", servers: true },
      { to: "/data", label: "Backups and data", icon: "data" },
      { to: "/players", label: "Bans and whitelist", icon: "ban", role: "admin" },
      { to: "/templates", label: "Templates", icon: "templates" },
    ],
  },
  {
    label: "History",
    items: [
      { to: "/activity", label: "Activity", icon: "activity", servers: true },
      { to: "/logs", label: "Logs", icon: "logs", role: "operator", servers: true },
    ],
  },
  {
    label: "Administration",
    items: [
      { to: "/users", label: "Users", icon: "users", role: "admin" },
      { to: "/audit", label: "Audit log", icon: "audit", role: "admin" },
      { to: "/settings", label: "Settings", icon: "settings", role: "admin" },
    ],
  },
];

type Screen = Needs & { path: string; element: ReactNode; children?: ReactNode };

export const screens: Screen[] = [
  { path: "/", servers: true, element: later(() => import("@/features/home/HomePage"), "HomePage") },
  { path: "/servers", servers: true, element: <ServersPage /> },
  {
    path: "/servers/:id",
    servers: true,
    element: <ServerPage />,
    children: (
      <>
        <Route index element={<ServerOverview />} />
        <Route path="proxy" element={later(() => import("@/features/proxies/ProxyTab"), "ProxyTab")} />
        <Route path="performance" element={later(() => import("@/features/servers/PerformanceTab"), "PerformanceTab")} />
        <Route path="logs" element={later(() => import("@/features/servers/LogsTab"), "LogsTab")} />
        <Route path="customizations" element={later(() => import("@/features/customizations/CustomizationsTab"), "CustomizationsTab")} />
        <Route path="plugins" element={later(() => import("@/features/plugins/PluginsTab"), "PluginsTab")} />
        <Route path="portals" element={later(() => import("@/features/lobby/PortalsTab"), "PortalsTab")} />
        <Route path="map" element={later(() => import("@/features/map/MapTab"), "MapTab")} />
        <Route path="addons" element={later(() => import("@/features/addons/AddonsTab"), "AddonsTab")} />
        <Route path="packs" element={later(() => import("@/features/packs/PacksTab"), "PacksTab")} />
        <Route path="players" element={later(() => import("@/features/servers/PlayersTab"), "PlayersTab")} />
        <Route path="settings" element={later(() => import("@/features/servers/SettingsTab"), "SettingsTab")} />
        <Route path="backups" element={later(() => import("@/features/backups/BackupsTab"), "BackupsTab")} />
        <Route path="files" element={later(() => import("@/features/files/FilesTab"), "FilesTab")} />
      </>
    ),
  },
  { path: "/servers/:id/modpack", servers: true, role: "admin", element: later(() => import("@/features/modpacks/ModpackUpdatePage"), "ModpackUpdatePage") },
  { path: "/deploy", role: "admin", element: later(() => import("@/features/deploy/DeployPage"), "DeployPage") },
  { path: "/browse", role: "admin", element: later(() => import("@/features/browse/BrowsePage"), "BrowseStart") },
  { path: "/browse/addons", servers: true, role: "admin", element: later(() => import("@/features/browse/BrowsePage"), "BedrockAddonsPage") },
  { path: "/browse/:section", role: "admin", element: later(() => import("@/features/browse/BrowsePage"), "BrowsePage") },
  { path: "/browse/modpacks/upload", role: "admin", element: later(() => import("@/features/modpacks/ServerPackPage"), "ServerPackPage") },
  { path: "/browse/modpacks/:source/:id", role: "admin", element: later(() => import("@/features/modpacks/ModpackPage"), "ModpackPage") },
  { path: "/browse/worlds/:id", role: "admin", element: later(() => import("@/features/worlds/WorldPage"), "WorldPage") },
  { path: "/browse/addons/:id", servers: true, role: "admin", element: later(() => import("@/features/addons/AddonPage"), "AddonPage") },
  // Installed apps and bookmarks still have these.
  ...["/modpacks", "/worlds", "/addons"].map((path) => ({ path, element: <Moved /> })),
  { path: "/import", role: "admin", element: later(() => import("@/features/deploy/ImportPage"), "ImportPage") },
  { path: "/hosts", element: later(() => import("@/features/hosts/HostsPage"), "HostsPage") },
  { path: "/hosts/new", role: "admin", element: later(() => import("@/features/hosts/AddHostPage"), "AddHostPage") },
  { path: "/hosts/:id", element: later(() => import("@/features/hosts/HostPage"), "HostPage") },
  { path: "/hosts/:id/performance", element: later(() => import("@/features/hosts/HostPerformance"), "HostPerformancePage") },
  { path: "/groups", servers: true, element: later(() => import("@/features/groups/GroupsPage"), "GroupsPage") },
  { path: "/players", role: "admin", element: later(() => import("@/features/players/PlayersPage"), "PlayersPage") },
  { path: "/updates", servers: true, element: later(() => import("@/features/updates/UpdatesPage"), "UpdatesPage") },
  { path: "/activity", servers: true, element: later(() => import("@/features/activity/ActivityPages"), "ActivityPage") },
  { path: "/activity/jobs/:id", servers: true, element: later(() => import("@/features/activity/ActivityPages"), "JobPage") },
  { path: "/activity/batches/:id", servers: true, element: later(() => import("@/features/activity/ActivityPages"), "BatchPage") },
  { path: "/alerts", servers: true, element: later(() => import("@/features/alerts/AlertsPage"), "AlertsPage") },
  { path: "/logs", servers: true, role: "operator", element: later(() => import("@/features/logs/LogsPages"), "LogsPage") },
  { path: "/logs/:id", servers: true, role: "operator", element: later(() => import("@/features/logs/LogsPages"), "LogPage") },
  { path: "/data", element: later(() => import("@/features/data/DataPage"), "DataPage") },
  { path: "/templates", element: later(() => import("@/features/templates/TemplatesPage"), "TemplatesPage") },
  { path: "/users", role: "admin", element: later(() => import("@/features/users/UsersPage"), "UsersPage") },
  { path: "/audit", role: "admin", element: later(() => import("@/features/audit/AuditPage"), "AuditPage") },
  { path: "/settings", role: "admin", element: later(() => import("@/features/settings/SettingsPage"), "SettingsPage") },
  { path: "/account", servers: true, element: later(() => import("@/features/account/AccountPage"), "AccountPage") },
  { path: "/about", servers: true, element: later(() => import("@/features/about/AboutPage"), "AboutPage") },
];
