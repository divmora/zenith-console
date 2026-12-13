import { createContext, useContext, useEffect, useState } from "react";
import { NavLink, Route, Routes } from "react-router-dom";
import { BarChart3, Cpu, KeyRound, ListTodo, LogOut, Moon, Plus, Sun, Warehouse } from "lucide-react";
import { get, post, setCSRF } from "@/api";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import type { Me } from "@/types";
import TasksPage from "@/pages/Tasks";
import NewTaskPage from "@/pages/NewTask";
import TaskPage from "@/pages/Task";
import ReposPage from "@/pages/Repos";
import LicensePage from "@/pages/License";
import ModelsPage from "@/pages/Models";
import UsagePage from "@/pages/Usage";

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
      <div className="min-h-screen">
        <TopBar />
        <main className="mx-auto max-w-6xl px-4 py-8 sm:px-6">
          <Routes>
            <Route path="/" element={<TasksPage />} />
            <Route path="/tasks/new" element={<NewTaskPage />} />
            <Route path="/tasks/:id" element={<TaskPage />} />
            <Route path="/repos" element={<ReposPage />} />
            <Route path="/models" element={<ModelsPage />} />
            <Route path="/usage" element={<UsagePage />} />
            <Route path="/license" element={<LicensePage />} />
            <Route path="*" element={<p className="text-sm text-muted-foreground">There is no page here.</p>} />
          </Routes>
        </main>
      </div>
    </MeContext.Provider>
  );
}

function TopBar() {
  const me = useMe();
  const nav = [
    { to: "/", label: "Tasks", icon: ListTodo, end: true },
    { to: "/repos", label: "Repositories", icon: Warehouse },
    { to: "/models", label: "Models", icon: Cpu },
    { to: "/usage", label: "Usage", icon: BarChart3 },
    { to: "/license", label: "Licence", icon: KeyRound },
  ];
  async function signOut() {
    await post("/auth/logout").catch(() => undefined);
    location.href = "/";
  }
  return (
    <header className="border-b bg-card">
      <div className="mx-auto flex h-14 max-w-6xl items-center gap-6 px-4 sm:px-6">
        <NavLink to="/" className="flex items-center gap-2 font-semibold">
          <img src="/assets/favicon.svg" alt="" className="size-6" />
          Zenith Console
        </NavLink>
        <nav className="flex items-center gap-1 text-sm">
          {nav.map((n) => (
            <NavLink
              key={n.to}
              to={n.to}
              end={n.end}
              className={({ isActive }) =>
                cn("flex items-center gap-1.5 rounded-md px-2.5 py-1.5 text-muted-foreground hover:bg-accent hover:text-foreground", isActive && "bg-accent text-foreground")
              }
            >
              <n.icon className="size-4" aria-hidden />
              <span className="hidden sm:inline">{n.label}</span>
            </NavLink>
          ))}
        </nav>
        <div className="ml-auto flex items-center gap-2">
          <Button asChild size="sm">
            <NavLink to="/tasks/new">
              <Plus /> New task
            </NavLink>
          </Button>
          <ThemeToggle />
          <span className="hidden text-right text-xs leading-tight text-muted-foreground md:block">
            <span className="block text-foreground">{me.name || me.email}</span>
            {me.role}
          </span>
          <Button variant="ghost" size="icon-sm" onClick={signOut} title="Sign out" aria-label="Sign out">
            <LogOut />
          </Button>
        </div>
      </div>
    </header>
  );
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
    <Button variant="ghost" size="icon-sm" onClick={toggle} title="Toggle dark mode" aria-label="Toggle dark mode">
      {dark ? <Sun /> : <Moon />}
    </Button>
  );
}
