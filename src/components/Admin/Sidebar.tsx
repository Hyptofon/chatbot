import {
  BarChart3,
  FileText,
  MessageCircle,
  LogOut,
  Activity,
  MessageSquareDashed,
  Shield,
  ArrowLeft,
  Cpu,
} from "lucide-react";
import { cn } from "@/lib/utils";
import { motion } from "motion/react";
import { ThemeSwitcher } from "./ThemeSwitcher";

/** Identifies one of the admin panel tabs. */
export type Tab = "overview" | "documents" | "queries" | "models" | "prompts" | "audit";

interface NavItem {
  id: Tab;
  label: string;
  icon: React.ReactNode;
}

interface NavGroup {
  title?: string;
  items: NavItem[];
}

const NAV_GROUPS: NavGroup[] = [
  {
    title: "Аналітика та моніторинг",
    items: [
      { id: "overview", label: "Аналітика", icon: <BarChart3 size={18} strokeWidth={1.8} /> },
      { id: "queries", label: "Запити", icon: <MessageCircle size={18} strokeWidth={1.8} /> },
    ],
  },
  {
    title: "Контент та знання",
    items: [
      { id: "documents", label: "База знань", icon: <FileText size={18} strokeWidth={1.8} /> },
    ],
  },
  {
    title: "Система",
    items: [
      { id: "models", label: "Моделі OpenRouter", icon: <Cpu size={18} strokeWidth={1.8} /> },
      { id: "prompts", label: "A/B Промпти", icon: <MessageSquareDashed size={18} strokeWidth={1.8} /> },
      { id: "audit", label: "Audit Log", icon: <Shield size={18} strokeWidth={1.8} /> },
    ],
  },
];

export function Sidebar({
  active,
  onChange,
  onLogout,
}: {
  active: Tab;
  onChange: (tab: Tab) => void;
  onLogout: () => void;
}) {
  return (
    <aside className="fixed inset-y-0 left-0 z-50 flex w-[220px] flex-col border-r border-sidebar-border bg-sidebar backdrop-blur-xl md:w-[240px] text-sidebar-foreground transition-colors duration-200">
      {/* Brand Header */}
      <div className="flex items-center gap-3 border-b border-sidebar-border px-5 py-5 mb-2">
        <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-primary/10 text-primary">
          <Activity size={18} strokeWidth={2} />
        </div>
        <div className="hidden md:block">
          <div className="text-sm font-semibold text-foreground leading-none">Admin Panel</div>
          <div className="mt-0.5 text-[10px] text-muted-foreground">Chatbot Admin</div>
        </div>
      </div>

      {/* Navigation list */}
      <nav className="flex flex-1 flex-col gap-3 px-3 py-2 overflow-y-auto">
        {NAV_GROUPS.map((group, groupIdx) => (
          <div key={groupIdx} className="flex flex-col gap-1">
            {group.title && (
              <span className="mb-1 px-3 text-[10px] font-bold uppercase tracking-[0.15em] text-muted-foreground/70">
                {group.title}
              </span>
            )}
            {group.items.map((item) => {
              const isItemActive = active === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => onChange(item.id)}
                  className={cn(
                    "relative flex w-full items-center gap-2.5 rounded-xl px-3 py-2.5 text-left text-[13px] font-medium transition-all duration-200 cursor-pointer",
                    isItemActive
                      ? "text-primary font-semibold"
                      : "text-muted-foreground hover:bg-sidebar-accent hover:text-sidebar-accent-foreground"
                  )}
                >
                  {isItemActive && (
                    <motion.div
                      layoutId="sidebar-active"
                      className="absolute inset-0 rounded-xl bg-primary/10 ring-1 ring-primary/20"
                      transition={{ type: "spring", stiffness: 350, damping: 30 }}
                    />
                  )}
                  <span className={cn("relative z-10", isItemActive && "text-primary")}>{item.icon}</span>
                  <span className="relative z-10 hidden md:inline">{item.label}</span>
                </button>
              );
            })}
          </div>
        ))}
      </nav>

      {/* Theme Switcher */}
      <div className="px-3 pb-2">
        <ThemeSwitcher />
      </div>

      {/* Back to Chat + Logout */}
      <div className="border-t border-sidebar-border px-3 py-3 space-y-1">
        <a
          href="/"
          className="flex w-full items-center gap-2.5 rounded-xl px-3 py-2 text-[13px] text-muted-foreground transition-all hover:bg-sidebar-accent hover:text-sidebar-accent-foreground"
        >
          <ArrowLeft size={16} strokeWidth={1.8} />
          <span className="hidden md:inline">До чату</span>
        </a>
        <button
          type="button"
          onClick={onLogout}
          className="flex w-full items-center gap-2.5 rounded-xl px-3 py-2.5 text-[13px] text-muted-foreground transition-all hover:bg-destructive/10 hover:text-destructive cursor-pointer"
        >
          <LogOut size={18} strokeWidth={1.8} />
          <span className="hidden md:inline">Вийти</span>
        </button>
      </div>
    </aside>
  );
}
