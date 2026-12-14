import * as React from "react";
import { PanelLeft } from "lucide-react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// A dashboard sidebar in the shape of shadcn/ui's sidebar, written for the
// console's strict CSP (style-src 'self'): no inline styles, no CSS variables
// set from React, and no portals. The same <aside> is a collapsible rail from
// md up and an off-canvas drawer below it.

const STORAGE_KEY = "zc-sidebar";
const SHORTCUT = "b";
const DESKTOP = "(min-width: 768px)";

type SidebarState = {
  // collapsed is the desktop rail (icons only); it is remembered.
  collapsed: boolean;
  setCollapsed: (v: boolean) => void;
  // mobileOpen is the drawer below md; it closes on navigation.
  mobileOpen: boolean;
  setMobileOpen: (v: boolean) => void;
  toggle: () => void;
};

const SidebarContext = React.createContext<SidebarState | null>(null);

export function useSidebar(): SidebarState {
  const ctx = React.useContext(SidebarContext);
  if (!ctx) throw new Error("useSidebar must be used within a SidebarProvider");
  return ctx;
}

function readCollapsed(): boolean {
  try {
    return localStorage.getItem(STORAGE_KEY) === "collapsed";
  } catch {
    return false;
  }
}

export function SidebarProvider({ children, className }: { children: React.ReactNode; className?: string }) {
  const [collapsed, setCollapsedState] = React.useState(readCollapsed);
  const [mobileOpen, setMobileOpen] = React.useState(false);

  const setCollapsed = React.useCallback((v: boolean) => {
    setCollapsedState(v);
    try {
      localStorage.setItem(STORAGE_KEY, v ? "collapsed" : "expanded");
    } catch {
      /* private mode */
    }
  }, []);

  const toggle = React.useCallback(() => {
    if (window.matchMedia(DESKTOP).matches) setCollapsed(!collapsed);
    else setMobileOpen((o) => !o);
  }, [collapsed, setCollapsed]);

  // Ctrl/Cmd+B toggles the sidebar; Escape closes the mobile drawer.
  React.useEffect(() => {
    function onKey(e: KeyboardEvent) {
      if (e.key.toLowerCase() === SHORTCUT && (e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey) {
        e.preventDefault();
        toggle();
      } else if (e.key === "Escape") {
        setMobileOpen(false);
      }
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [toggle]);

  // The drawer closes when the window grows past md, and locks page scroll while open.
  React.useEffect(() => {
    const mq = window.matchMedia(DESKTOP);
    const onChange = () => mq.matches && setMobileOpen(false);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);
  React.useEffect(() => {
    document.documentElement.classList.toggle("overflow-hidden", mobileOpen);
  }, [mobileOpen]);

  const value = React.useMemo(
    () => ({ collapsed, setCollapsed, mobileOpen, setMobileOpen, toggle }),
    [collapsed, setCollapsed, mobileOpen, toggle],
  );
  return (
    <SidebarContext.Provider value={value}>
      <div
        data-sidebar-state={collapsed ? "collapsed" : "expanded"}
        className={cn("group/layout flex min-h-svh w-full", className)}
      >
        {children}
      </div>
    </SidebarContext.Provider>
  );
}

export function Sidebar({ children, className }: { children: React.ReactNode; className?: string }) {
  const { collapsed, mobileOpen, setMobileOpen } = useSidebar();
  return (
    <>
      <div
        aria-hidden
        onClick={() => setMobileOpen(false)}
        className={cn(
          "fixed inset-0 z-40 bg-black/50 transition-opacity md:hidden",
          mobileOpen ? "opacity-100" : "pointer-events-none opacity-0",
        )}
      />
      <aside
        data-state={collapsed ? "collapsed" : "expanded"}
        data-mobile-open={mobileOpen}
        aria-label="Main navigation"
        className={cn(
          "group/sidebar fixed inset-y-0 left-0 z-50 flex w-72 flex-col border-r border-sidebar-border bg-sidebar text-sidebar-foreground",
          // Mobile: an off-canvas drawer.
          "-translate-x-full transition-transform duration-200 ease-out data-[mobile-open=true]:translate-x-0 max-md:invisible max-md:data-[mobile-open=true]:visible",
          // Desktop: always shown, a full sidebar or an icon rail.
          "md:z-30 md:w-60 md:translate-x-0 md:transition-[width] md:data-[state=collapsed]:w-14",
          className,
        )}
      >
        {children}
      </aside>
      {/* Reserves the sidebar's width in the page flow on desktop. */}
      <div aria-hidden className="hidden shrink-0 transition-[width] duration-200 ease-out md:block md:w-60 group-data-[sidebar-state=collapsed]/layout:md:w-14" />
    </>
  );
}

export function SidebarInset({ children, className }: { children: React.ReactNode; className?: string }) {
  return <div className={cn("flex min-w-0 flex-1 flex-col", className)}>{children}</div>;
}

export function SidebarTrigger({ className }: { className?: string }) {
  const { toggle, collapsed } = useSidebar();
  return (
    <Button
      variant="ghost"
      size="icon-sm"
      onClick={toggle}
      className={cn("-ml-1", className)}
      title="Toggle sidebar (Ctrl+B)"
      aria-label="Toggle sidebar"
      aria-expanded={!collapsed}
    >
      <PanelLeft />
    </Button>
  );
}

export function SidebarHeader({ children, className }: { children: React.ReactNode; className?: string }) {
  return <div className={cn("flex flex-col gap-2 p-3 md:group-data-[state=collapsed]/sidebar:px-2", className)}>{children}</div>;
}

export function SidebarContent({ children, className }: { children: React.ReactNode; className?: string }) {
  return <div className={cn("flex min-h-0 flex-1 flex-col gap-1 overflow-x-hidden overflow-y-auto px-3 py-2 md:group-data-[state=collapsed]/sidebar:px-2", className)}>{children}</div>;
}

export function SidebarFooter({ children, className }: { children: React.ReactNode; className?: string }) {
  return <div className={cn("flex flex-col gap-2 border-t border-sidebar-border p-3 md:group-data-[state=collapsed]/sidebar:px-2", className)}>{children}</div>;
}

export function SidebarGroup({ label, children }: { label?: string; children: React.ReactNode }) {
  return (
    <div className="flex flex-col gap-0.5 py-1">
      {label && (
        <div className="flex h-7 items-center px-2 text-xs font-medium text-sidebar-foreground/60 md:group-data-[state=collapsed]/sidebar:hidden">
          {label}
        </div>
      )}
      {label && <div aria-hidden className="mx-2 my-2 hidden border-t border-sidebar-border md:group-data-[state=collapsed]/sidebar:block" />}
      <ul className="flex flex-col gap-0.5">{children}</ul>
    </div>
  );
}

// sidebarItemClass styles a menu link or button; collapsed, only its icon shows.
export function sidebarItemClass(active: boolean): string {
  return cn(
    "flex h-8 w-full items-center gap-2.5 overflow-hidden rounded-md px-2 text-sm whitespace-nowrap text-sidebar-foreground/80 outline-none",
    "hover:bg-sidebar-accent hover:text-sidebar-accent-foreground focus-visible:ring-2 focus-visible:ring-ring/50",
    "[&>svg]:size-4 [&>svg]:shrink-0 md:group-data-[state=collapsed]/sidebar:justify-center md:group-data-[state=collapsed]/sidebar:px-0",
    active && "bg-sidebar-accent font-medium text-sidebar-accent-foreground",
  );
}

// SidebarLabel is text that hides when the rail is collapsed.
export function SidebarLabel({ children, className }: { children: React.ReactNode; className?: string }) {
  return <span className={cn("truncate md:group-data-[state=collapsed]/sidebar:hidden", className)}>{children}</span>;
}
