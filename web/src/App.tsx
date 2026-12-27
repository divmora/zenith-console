import { createContext, useContext, useEffect, useState } from "react";
import { NavLink, Route, Routes, useLocation } from "react-router-dom";
import { Activity, BarChart3, Bell, CalendarClock, ChevronRight, Cpu, KeyRound, ListTodo, LogOut, Moon, Plus, ScanSearch, ScrollText, Sun, Terminal, Warehouse, type LucideIcon } from "lucide-react";
import { get, post, setCSRF } from "@/api";
import { Button } from "@/components/ui/button";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarHeader,
  SidebarInset,
  SidebarLabel,
  SidebarProvider,
  SidebarTrigger,
  sidebarItemClass,
  useSidebar,
} from "@/components/ui/sidebar";
import { cn } from "@/lib/utils";
import type { Me } from "@/types";
import TasksPage from "@/pages/Tasks";
import NewTaskPage from "@/pages/NewTask";
import TaskPage from "@/pages/Task";
import FindingsPage from "@/pages/Findings";
import EnvironmentPage from "@/pages/Environment";
import FindingPage from "@/pages/Finding";
import ReposPage from "@/pages/Repos";
import LicensePage from "@/pages/License";
import ModelsPage from "@/pages/Models";
import UsagePage from "@/pages/Usage";
import SchedulesPage from "@/pages/Schedules";
import AuditPage from "@/pages/Audit";
import TokensPage from "@/pages/Tokens";
import MetricsPage from "@/pages/Metrics";
import NotificationsPage from "@/pages/Notifications";

const MeContext = createContext<Me | null>(null);

// useMe is the signed-in user (always set inside the app).
export function useMe(): Me {
  return useContext(MeContext)!;
}

export default function App() {
  const [me, setMe] = useState<Me | null>(null);
  const [error, setError] = useState("");
  useEffect(() => {
    get<Me>("/api/v1/me")
      .then((m) => {
        setCSRF(m.csrf);
        setMe(m);
      })
      .catch((e) => setError(e.message));
  }, []);
  if (error && error !== "signed out") {
    return <p className="p-8 text-sm text-destructive">The console could not load your session: {error}</p>;
  }
  if (!me) return null;
  return (
    <MeContext.Provider value={me}>
      <SidebarProvider>
        <AppSidebar />
        <SidebarInset>
          <PageBar />
          <main className="mx-auto w-full max-w-6xl px-4 py-8 sm:px-6">
            <Routes>
              <Route path="/" element={<TasksPage />} />
              <Route path="/tasks/new" element={<NewTaskPage />} />
              <Route path="/tasks/:id" element={<TaskPage />} />
              <Route path="/findings" element={<FindingsPage />} />
              <Route path="/findings/:id" element={<FindingPage />} />
              <Route path="/repos" element={<ReposPage />} />
              <Route path="/repos/:id/environment" element={<EnvironmentPage />} />
              <Route path="/models" element={<ModelsPage />} />
              <Route path="/usage" element={<UsagePage />} />
              <Route path="/schedules" element={<SchedulesPage />} />
              <Route path="/audit" element={<AuditPage />} />
              <Route path="/stats" element={<MetricsPage />} />
              <Route path="/notifications" element={<NotificationsPage />} />
              <Route path="/tokens" element={<TokensPage />} />
              <Route path="/license" element={<LicensePage />} />
              <Route path="*" element={<p className="text-sm text-muted-foreground">There is no page here.</p>} />
            </Routes>
          </main>
        </SidebarInset>
      </SidebarProvider>
    </MeContext.Provider>
  );
}

type NavItem = { to: string; label: string; icon: LucideIcon; match: (path: string) => boolean };

function useNav(): { label: string; items: NavItem[] }[] {
  const me = useMe();
  const exact = (to: string) => (p: string) => p === to;
  const prefix = (to: string) => (p: string) => p === to || p.startsWith(to + "/");
  return [
    {
      label: "Workspace",
      items: [
        // Task pages belong to Tasks; the new task form has its own button.
        { to: "/", label: "Tasks", icon: ListTodo, match: (p) => p === "/" || (p.startsWith("/tasks/") && p !== "/tasks/new") },
        { to: "/findings", label: "Findings", icon: ScanSearch, match: prefix("/findings") },
        { to: "/schedules", label: "Schedules", icon: CalendarClock, match: prefix("/schedules") },
        { to: "/repos", label: "Repositories", icon: Warehouse, match: prefix("/repos") },
      ],
    },
    {
      label: "Insights",
      items: [
        { to: "/usage", label: "Usage", icon: BarChart3, match: prefix("/usage") },
        { to: "/stats", label: "Metrics", icon: Activity, match: prefix("/stats") },
        ...(me.role === "admin" ? [{ to: "/audit", label: "Audit", icon: ScrollText, match: prefix("/audit") }] : []),
      ],
    },
    {
      label: "Settings",
      items: [
        { to: "/models", label: "Models", icon: Cpu, match: prefix("/models") },
        { to: "/notifications", label: "Notifications", icon: Bell, match: exact("/notifications") },
        { to: "/tokens", label: "API tokens", icon: Terminal, match: exact("/tokens") },
        { to: "/license", label: "Licence", icon: KeyRound, match: exact("/license") },
      ],
    },
  ];
}

function AppSidebar() {
  const me = useMe();
  const { pathname } = useLocation();
  const { setMobileOpen } = useSidebar();
  const groups = useNav();
  // Following a link closes the mobile drawer.
  useEffect(() => {
    setMobileOpen(false);
  }, [pathname, setMobileOpen]);
  async function signOut() {
    await post("/auth/logout").catch(() => undefined);
    location.href = "/";
  }
  const who = me.name || me.email;
  return (
    <Sidebar>
      <SidebarHeader>
        <NavLink to="/" className="flex h-10 items-center gap-2.5 overflow-hidden rounded-md px-1.5 font-semibold whitespace-nowrap md:group-data-[state=collapsed]/sidebar:justify-center md:group-data-[state=collapsed]/sidebar:px-0" title="Zenith Console">
          <img src="/assets/favicon.svg" alt="" className="size-7 shrink-0" />
          <SidebarLabel>Zenith Console</SidebarLabel>
        </NavLink>
        <Button asChild size="sm" className="w-full md:group-data-[state=collapsed]/sidebar:size-8 md:group-data-[state=collapsed]/sidebar:px-0">
          <NavLink to="/tasks/new" title="New task" aria-label="New task">
            <Plus /> <SidebarLabel>New task</SidebarLabel>
          </NavLink>
        </Button>
      </SidebarHeader>
      <SidebarContent>
        {groups.map((g) => (
          <SidebarGroup key={g.label} label={g.label}>
            {g.items.map((n) => {
              const active = n.match(pathname);
              return (
                <li key={n.to}>
                  <NavLink to={n.to} title={n.label} aria-current={active ? "page" : undefined} className={sidebarItemClass(active)}>
                    <n.icon aria-hidden />
                    <SidebarLabel>{n.label}</SidebarLabel>
                  </NavLink>
                </li>
              );
            })}
          </SidebarGroup>
        ))}
      </SidebarContent>
      <SidebarFooter>
        <div className="flex items-center gap-2.5 overflow-hidden px-1 md:group-data-[state=collapsed]/sidebar:justify-center md:group-data-[state=collapsed]/sidebar:px-0" title={`${who} (${me.role})`}>
          <span className="flex size-8 shrink-0 items-center justify-center rounded-full bg-sidebar-accent text-xs font-medium" aria-hidden>
            {initials(who)}
          </span>
          <span className="min-w-0 flex-1 text-xs leading-tight md:group-data-[state=collapsed]/sidebar:hidden">
            <span className="block truncate font-medium text-sidebar-foreground">{who}</span>
            <span className="block truncate text-muted-foreground">
              {me.role}
              {me.name && me.email ? ` · ${me.email}` : ""}
            </span>
          </span>
        </div>
        <div className="flex items-center gap-1 md:group-data-[state=collapsed]/sidebar:flex-col">
          <ThemeToggle />
          <button type="button" onClick={signOut} title="Sign out" aria-label="Sign out" className={cn(sidebarItemClass(false), "flex-1")}>
            <LogOut aria-hidden />
            <SidebarLabel>Sign out</SidebarLabel>
          </button>
        </div>
      </SidebarFooter>
    </Sidebar>
  );
}

// PageBar is the slim bar above each page: the sidebar toggle and where you are.
function PageBar() {
  const { pathname } = useLocation();
  const groups = useNav();
  const item = groups.flatMap((g) => g.items.map((i) => ({ ...i, group: g.label }))).find((i) => i.match(pathname));
  const here = pathname === "/tasks/new" ? { group: "Workspace", label: "New task" } : item;
  return (
    <header className="sticky top-0 z-20 flex h-14 shrink-0 items-center gap-2 border-b bg-background/85 px-4 backdrop-blur sm:px-6">
      <SidebarTrigger />
      <div aria-hidden className="mx-1 h-4 border-l" />
      <NavLink to="/" className="flex items-center gap-2 font-semibold md:hidden">
        <img src="/assets/favicon.svg" alt="" className="size-5" />
      </NavLink>
      {here && (
        <nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-1.5 text-sm">
          <span className="hidden text-muted-foreground sm:inline">{here.group}</span>
          <ChevronRight className="hidden size-3.5 text-muted-foreground sm:inline" aria-hidden />
          <span className="truncate font-medium">{pathname.startsWith("/tasks/") && pathname !== "/tasks/new" ? "Task" : here.label}</span>
        </nav>
      )}
    </header>
  );
}

function initials(s: string): string {
  const parts = s.replace(/@.*/, "").split(/[\s._-]+/).filter(Boolean);
  return ((parts[0]?.[0] ?? "") + (parts[1]?.[0] ?? "")).toUpperCase() || "?";
}

function ThemeToggle() {
  const [dark, setDark] = useState(() => document.documentElement.classList.contains("dark"));
  function toggle() {
    const next = dark ? "light" : "dark";
    try {
      localStorage.setItem("zc-theme", next);
    } catch {
      /* private mode */
    }
    (window as unknown as { __zcApplyTheme?: () => void }).__zcApplyTheme?.();
    setDark(!dark);
  }
  return (
    <Button variant="ghost" size="icon-sm" onClick={toggle} title="Toggle dark mode" aria-label="Toggle dark mode" className="hover:bg-sidebar-accent">
      {dark ? <Sun /> : <Moon />}
    </Button>
  );
}
