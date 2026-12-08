import { useState, useEffect } from "react";
import { Toaster, toast } from "sonner";
import { AnimatePresence, motion } from "motion/react";
import {
  getToken,
  clearToken,
  refreshAccessToken,
  logout as apiLogout,
} from "./api";
import { LoginScreen } from "./LoginScreen";
import { Sidebar, type Tab } from "./Sidebar";
import { OverviewTab } from "./tabs/OverviewTab";
import { DocumentsTab } from "./tabs/DocumentsTab";
import { QueriesTab } from "./tabs/QueriesTab";
import { PromptsTab } from "./tabs/PromptsTab";
import { ModelsTab } from "./tabs/ModelsTab";
import { AuditTab } from "./tabs/AuditTab";
import { RefreshCw } from "lucide-react";
import { getSavedTheme, applyTheme, listenToSystemTheme } from "./theme";
import { ConfirmProvider } from "./context/ConfirmContext";

export default function AdminPanel() {
  const [tab, setTab] = useState<Tab>("overview");
  const [authed, setAuthed] = useState(false);
  const [ready, setReady] = useState(false);

  useEffect(() => {
    async function initAuth() {
      try {
        if (!getToken()) {
          await refreshAccessToken().catch(() => null);
        }
        setAuthed(!!getToken());
      } catch (err) {
        console.error("AdminPanel initAuth error:", err);
      } finally {
        setReady(true);
        applyTheme(getSavedTheme());
      }
    }

    initAuth();

    const unsubscribeTheme = listenToSystemTheme(() => {});
    return () => unsubscribeTheme();
  }, []);

  const handleLogout = async () => {
    try {
      await apiLogout();
    } catch {
      clearToken();
    }
    setAuthed(false);
    toast.success("Ви вийшли з системи");
  };

  if (!ready) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-background text-foreground">
        <motion.div
          animate={{ rotate: 360 }}
          transition={{ repeat: Infinity, duration: 1, ease: "linear" }}
        >
          <RefreshCw size={28} className="text-muted-foreground" />
        </motion.div>
      </div>
    );
  }

  if (!authed) {
    return (
      <>
        <Toaster
          toastOptions={{
            style: {
              background: "var(--card)",
              color: "var(--card-foreground)",
              borderColor: "var(--border)",
            },
          }}
        />
        <LoginScreen onAuth={() => setAuthed(true)} />
      </>
    );
  }

  return (
    <ConfirmProvider>
      <div className="flex min-h-screen bg-background font-[Roboto,system-ui,sans-serif] text-foreground antialiased transition-colors duration-200">
        <Toaster
          toastOptions={{
            style: {
              background: "var(--card)",
              color: "var(--card-foreground)",
              borderColor: "var(--border)",
            },
          }}
        />

        <Sidebar
          active={tab}
          onChange={setTab}
          onLogout={handleLogout}
        />

        <main className="ml-[220px] flex-1 overflow-y-auto p-6 md:ml-[240px] md:p-8">
          <div className="mx-auto max-w-[1400px]">
            <AnimatePresence mode="wait" initial={false}>
              <motion.div
                key={tab}
                initial={{ opacity: 0, y: 8 }}
                animate={{ opacity: 1, y: 0 }}
                exit={{ opacity: 0, y: -8 }}
                transition={{ duration: 0.25 }}
              >
                {tab === "overview" && <OverviewTab />}
                {tab === "documents" && <DocumentsTab />}
                {tab === "queries" && <QueriesTab />}
                {tab === "models" && <ModelsTab />}
                {tab === "prompts" && <PromptsTab />}
                {tab === "audit" && <AuditTab />}
              </motion.div>
            </AnimatePresence>
          </div>
        </main>
      </div>
    </ConfirmProvider>
  );
}
