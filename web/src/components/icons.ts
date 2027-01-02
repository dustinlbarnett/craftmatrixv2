import {
  Activity, Archive, ArrowDown, ArrowUp, Ban, Bell, Boxes, CalendarClock, Check, CircleArrowUp, CircleUser, CloudUpload, Copy, Download, Earth, Ellipsis, FileText,
  FilePlus, Folder, Globe, FolderInput, FolderPlus, HardDrive, KeyRound, Layers, LayoutTemplate, Link, LogOut, Minus, Network, Package, Pause, Play, Plus, Puzzle, RotateCw, ScrollText, Server,
  Info, Settings, ShieldCheck, Square, Trash2, Undo2, Upload, RefreshCw, Users, X, Zap, Pencil, Search, Compass, Monitor, Moon, Sun, Palette,
} from "lucide-react";

/** Icons by what they stand for, so a screen never names a drawing. */
export const icons = {
  servers: Boxes, hosts: Server, groups: Layers, schedules: CalendarClock, activity: Activity, alerts: Bell, logs: ScrollText,
  data: Archive, users: Users, templates: LayoutTemplate, audit: ShieldCheck, settings: Settings, account: CircleUser,
  start: Play, stop: Square, restart: RotateCw, kill: Zap, remove: Trash2, add: Plus, less: Minus, import: Upload, download: Download,
  more: Ellipsis, copy: Copy, close: X, up: ArrowUp, down: ArrowDown, undo: Undo2, edit: Pencil, search: Search, browse: Compass,
  signOut: LogOut, key: KeyRound, network: Network, disk: HardDrive, file: FileText, done: Check, ban: Ban, pause: Pause,
  folder: Folder, link: Link, newFile: FilePlus, newFolder: FolderPlus, move: FolderInput, cloud: CloudUpload, updates: RefreshCw, update: CircleArrowUp,
  device: Monitor, light: Sun, dark: Moon, theme: Palette, everywhere: Globe, modpack: Package, world: Earth, addon: Puzzle, about: Info,
};
export type IconName = keyof typeof icons;
