import {
  Activity, Archive, ArrowDown, ArrowUp, Ban, Boxes, CalendarClock, Check, CircleUser, Copy, Download, Ellipsis, FileText,
  HardDrive, KeyRound, Layers, LayoutTemplate, LogOut, Network, Pause, Play, Plus, RotateCw, ScrollText, Server,
  Settings, ShieldCheck, Square, Trash2, Undo2, Upload, Users, X, Zap, Pencil, Search,
} from "lucide-react";

/** Icons by what they stand for, so a screen never names a drawing. */
export const icons = {
  servers: Boxes, hosts: Server, groups: Layers, schedules: CalendarClock, activity: Activity, logs: ScrollText,
  data: Archive, users: Users, templates: LayoutTemplate, audit: ShieldCheck, settings: Settings, account: CircleUser,
  start: Play, stop: Square, restart: RotateCw, kill: Zap, remove: Trash2, add: Plus, import: Upload, download: Download,
  more: Ellipsis, copy: Copy, close: X, up: ArrowUp, down: ArrowDown, undo: Undo2, edit: Pencil, search: Search,
  signOut: LogOut, key: KeyRound, network: Network, disk: HardDrive, file: FileText, done: Check, ban: Ban, pause: Pause,
};
export type IconName = keyof typeof icons;
