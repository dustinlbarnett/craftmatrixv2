import { QueryClient, QueryClientProvider, useQuery, useQueryClient } from "@tanstack/react-query";
import { Suspense, useEffect, useRef } from "react";
import { BrowserRouter, Navigate, Outlet, Route, Routes, useLocation, useNavigate } from "react-router";
import { ApiError, api, call, codeOf, messageOf, queries, setCsrf, useAction, useLiveUpdates, whenSignedOut, type Schema } from "@/api";
import { AppShell, Button, EmptyState, GateLayout, LinkButton, Loading, Menu, NavChoice, Notice, Page, ToastProvider, useToast, type NavItem } from "@/components";
import { setMode, useLook } from "@/theme";
import { SignIn } from "@/features/auth/SignIn";
import { jobNames } from "@/features/words";
import { useAlertCount } from "@/features/alerts/AlertNotices";
import { useUpdateCount } from "@/features/updates/news";
import { drafts, draftsOf } from "@/lib/drafts";
import { stopTransfers, whenTransferEnds } from "@/lib/transfers";
import { InstallNotice } from "./InstallNotice";
import { forgetDevice, renewDevice } from "./push";
import { navigation, screens, type Needs } from "./screens";
import { allows, mayAnywhere, SessionContext, useUser } from "./session";

const client = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 15_000,
      retry: (failures, error) => failures < 2 && (!(error instanceof ApiError) || error.code === "network" || error.status >= 500),
    },
  },
});

export function App() {
  return (
    <QueryClientProvider client={client}>
      <BrowserRouter>
        <ToastProvider>
          <Routes>
            <Route path="/sign-in" element={<SignIn />} />
            <Route element={<SignedIn />}>
              <Route index element={<Navigate to="/servers" replace />} />
              {screens.map((s) => <Route key={s.path} path={s.path} element={<Allowed role={s.role} servers={s.servers}>{s.element}</Allowed>}>{s.children}</Route>)}
              <Route path="*" element={<NotFound />} />
            </Route>
          </Routes>
        </ToastProvider>
      </BrowserRouter>
    </QueryClientProvider>
  );
}

function SignedIn() {
  const queryClient = useQueryClient();
  const location = useLocation();
  const session = useQuery(queries.session());
  useEffect(() => {
    whenSignedOut(() => void queryClient.invalidateQueries({ queryKey: ["session"] }));
  }, [queryClient]);

  if (session.isPending) return <Loading label="Opening the console" />;
  if (session.isError && codeOf(session.error) !== "unauthenticated") {
    return (
      <GateLayout title="No connection" description={messageOf(session.error)}>
        <Button kind="primary" onClick={() => void session.refetch()}>Try again</Button>
      </GateLayout>
    );
  }
  if (session.isError || session.data.next_step !== "none") {
    return <Navigate to="/sign-in" state={{ from: location.pathname + location.search, state: location.state as unknown }} replace />;
  }
  setCsrf(session.data.csrf_token);
  if (draftsOf(session.data.user.username)) stopTransfers();
  return <SessionContext value={session.data}><Frame /></SessionContext>;
}

function Frame() {
  const user = useUser();
  const connected = useLiveUpdates(useFailureNews());
  const badges: Record<string, Pick<NavItem, "badge" | "badgeLabel">> = { "/updates": { badge: useUpdateCount() }, "/alerts": { badge: useAlertCount(), badgeLabel: "open" } };
  const version = useQuery(queries.updates()).data?.control_plane.version;
  const everything = user.role !== "limited"; // alerts on a device are about all servers
  useEffect(() => { if (everything) void renewDevice().catch(() => {}); }, [everything]); // the next start tries again
  useOpenedAlerts();
  const say = useToast();
  useEffect(() => whenTransferEnds((n) => say(n.tone, n.text, n.page, n.link)), [say]);
  const groups = navigation
    .map((g) => ({ ...g, items: g.items.filter((i) => opens(user, i)).map((i) => ({ ...i, label: user.role === "limited" ? i.shortLabel ?? i.label : i.label, ...badges[i.to] })) }))
    .filter((g) => g.items.length > 0);
  return (
    <AppShell
      nav={groups}
      account={<><ModeChoice /><AccountMenu /></>}
      version={version}
      notice={
        <>
          {!connected && <Notice tone="warn" title="Live updates are interrupted">What you see may be out of date. The console is trying to reconnect.</Notice>}
          <InstallNotice />
        </>
      }
    >
      <Suspense fallback={<Loading />}><Outlet /></Suspense>
    </AppShell>
  );
}

/** Says on any page that something this person started has failed, unless the page they look at says so itself. */
function useFailureNews() {
  const user = useUser();
  const say = useToast();
  const client = useQueryClient();
  const { pathname } = useLocation();
  const told = useRef(new Set<string>());
  return (job: Schema["Job"]) => {
    if (job.state !== "failed" || job.requested_by !== user.username || told.current.has(job.id)) return;
    told.current.add(job.id);
    if (pathname === `/servers/${job.instance_id}` || pathname === `/activity/jobs/${job.id}` || pathname === `/activity/batches/${job.batch_id}`) return;
    const server = client.getQueryData(queries.instances().queryKey)?.find((i) => i.id === job.instance_id)?.name;
    say("bad", `${server ? `${server}: ` : ""}${jobNames[job.type]} failed`, `/activity/jobs/${job.id}`);
  };
}

function ModeChoice() {
  return (
    <NavChoice label="Appearance" value={useLook().mode} onChange={setMode} options={[
      { value: "system", text: "Device", label: "Match device", icon: "device" },
      { value: "light", text: "Light", label: "Light mode", icon: "light" },
      { value: "dark", text: "Dark", label: "Dark mode", icon: "dark" },
    ]} />
  );
}

/** A click on a notification comes here if the console is open already. */
function useOpenedAlerts() {
  const navigate = useNavigate();
  useEffect(() => {
    const listen = (e: MessageEvent<{ open?: string }>) => { if (e.data?.open) void navigate(e.data.open); };
    navigator.serviceWorker?.addEventListener("message", listen);
    return () => navigator.serviceWorker?.removeEventListener("message", listen);
  }, [navigate]);
}

function AccountMenu() {
  const user = useUser();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const signOut = useAction(async () => {
    await forgetDevice(); // whoever signs in next should not get this person's alerts
    return call(api.DELETE("/auth/session"));
  }, {
    onSuccess: () => {
      queryClient.clear();
      drafts.clear();
      stopTransfers();
      void navigate("/sign-in");
    },
  });
  return (
    <Menu label={`Account: ${user.username}`} text={user.username} icon="account" onNav items={[
      { label: "Your account", icon: "key", onSelect: () => void navigate("/account") },
      { label: "Color theme", icon: "theme", onSelect: () => void navigate("/account") },
      { label: "About CraftMatrix", icon: "about", onSelect: () => void navigate("/about") },
      "separator",
      { label: "Sign out", icon: "signOut", onSelect: () => signOut.mutate() },
    ]} />
  );
}

const opens = (user: Schema["User"], { role = "viewer", servers }: Needs) => allows(user.role, role) || (servers === true && (role === "viewer" || mayAnywhere(user, role)));

function Allowed({ role = "viewer", servers, children }: Needs & { children: React.ReactNode }) {
  const user = useUser();
  if (opens(user, { role, servers })) return children;
  if (user.role === "limited") return <Page title="Not available"><EmptyState title="This page is for people who can see all servers">Ask an admin if you need access.</EmptyState></Page>;
  return <Page title="Not available"><EmptyState title={`This page needs the ${role} role`}>Ask an admin if you need access.</EmptyState></Page>;
}

function NotFound() {
  return <Page title="Page not found"><EmptyState title="There is nothing at this address" actions={<LinkButton to="/servers" kind="primary">Go to servers</LinkButton>} /></Page>;
}
