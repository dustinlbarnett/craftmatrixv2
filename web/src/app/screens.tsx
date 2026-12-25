import type { ReactNode } from "react";
import { Route } from "react-router";
import type { Schema } from "@/api";
import type { NavGroup, NavItem } from "@/components";
import { HostPage } from "@/features/hosts/HostPage";
import { HostsPage } from "@/features/hosts/HostsPage";
import { ServerOverview } from "@/features/servers/ServerOverview";
import { ServerPage } from "@/features/servers/ServerPage";
import { ServersPage } from "@/features/servers/ServersPage";

type Role = Schema["Role"];

export const navigation: (Omit<NavGroup, "items"> & { items: (NavItem & { role?: Role })[] })[] = [
  {
    items: [
      { to: "/servers", label: "Servers", icon: "servers" },
      { to: "/hosts", label: "Hosts", icon: "hosts" },
    ],
  },
];

export const screens: { path: string; element: ReactNode; role?: Role; children?: ReactNode }[] = [
  { path: "/servers", element: <ServersPage /> },
  { path: "/servers/:id", element: <ServerPage />, children: <Route index element={<ServerOverview />} /> },
  { path: "/hosts", element: <HostsPage /> },
  { path: "/hosts/:id", element: <HostPage /> },
];
