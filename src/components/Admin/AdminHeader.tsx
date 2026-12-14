import { useState, useRef } from "react";
import {
  ArrowUpRight,
  LogOut,
  Menu,
  X,
  Sun,
  Moon,
  Monitor,
} from "lucide-react";
import { getSavedTheme, setTheme, type ThemeMode } from "./theme";
export const sections = {
  overview: "Аналітика",
  queries: "Запити",
  documents: "База знань",
  models: "Моделі",
  prompts: "Промпти",
  audit: "Журнал дій",
};
export type Tab = keyof typeof sections;
export function Brand() {
  return (
    <a href="/" className="admin-brand" aria-label="Kafedra.AI — головна">
      <img src="/favicon.svg" alt="" width="32" height="32" />
      Kafedra<span>.AI</span>
    </a>
  );
}
export function AdminHeader({
  active,
  onChange,
  onLogout,
}: {
  active: Tab;
  onChange: (id: Tab) => void;
  onLogout: () => void;
}) {
  const [menu, setMenu] = useState(false);
  const toggle = useRef<HTMLButtonElement>(null);
  const [theme, choose] = useState(getSavedTheme);
  const modes = [
    ["dark", "Темна", Moon],
    ["light", "Світла", Sun],
    ["system", "Системна", Monitor],
  ] as const;
  function change(mode: ThemeMode) {
    setTheme(mode);
    choose(mode);
  }
  return (
    <header
      className="admin-head"
      onKeyDown={(e) => {
        if (menu && e.key === "Escape") {
          setMenu(false);
          toggle.current?.focus();
        }
      }}
    >
      <div className="admin-bar">
        <Brand />
        <span className="admin-context">Панель керування</span>
        <div className="admin-modes" role="group" aria-label="Тема">
          {modes.map(([mode, label, Icon]) => (
            <button
              key={mode}
              title={label}
              aria-label={label}
              aria-pressed={theme === mode}
              onClick={() => change(mode)}
            >
              <Icon size={16} />
            </button>
          ))}
        </div>
        <button
          className="admin-menu"
          ref={toggle}
          aria-expanded={menu}
          aria-controls="admin-nav"
          aria-label="Меню"
          onClick={() => setMenu(!menu)}
        >
          {menu ? <X /> : <Menu />}
        </button>
      </div>
      <div className="admin-links" id="admin-nav" data-open={menu}>
        <nav aria-label="Розділи панелі">
          {(Object.keys(sections) as Tab[]).map((id) => (
            <button
              key={id}
              aria-current={active === id ? "page" : undefined}
              onClick={() => {
                onChange(id);
                if (menu) toggle.current?.focus();
                setMenu(false);
              }}
            >
              {sections[id]}
            </button>
          ))}
        </nav>
        <a href="/chat">
          Чат <ArrowUpRight size={15} />
        </a>
        <button onClick={onLogout}>
          Вийти <LogOut size={15} />
        </button>
      </div>
    </header>
  );
}
