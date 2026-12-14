import { useState, type FormEvent } from "react";
import { ArrowLeft, ArrowUpRight, Eye, EyeOff, Loader2 } from "lucide-react";
import { Brand } from "./AdminHeader";
import KnowledgeArch from "../KnowledgeArch";
import KnowledgeField from "../KnowledgeField";
import { ApiError, loginWithPassword } from "./api";

export function LoginScreen({ onAuth }: { onAuth: () => void }) {
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!password || submitting) return;

    setErrorMsg(null);
    setSubmitting(true);
    try {
      await loginWithPassword(password);
      onAuth();
    } catch (err) {
      setErrorMsg(
        err instanceof ApiError && [401, 403].includes(err.status)
          ? "Неправильний пароль або немає доступу."
          : err instanceof ApiError && err.status === 429
            ? "Забагато спроб. Зачекайте й спробуйте знову."
            : "Не вдалося з’єднатися із сервером. Спробуйте пізніше.",
      );
    } finally {
      setSubmitting(false);
    }
  };
  return (
    <div className="admin-entry">
      <KnowledgeField variant="chat" />
      <header className="admin-bar">
        <Brand />
        <a className="admin-return" href="/">
          <ArrowLeft size={16} />
          На головну
        </a>
      </header>
      <main>
        <div>
          <p className="admin-kicker">Доступ для адміністраторів</p>
          <h1>
            Панель <br />
            <em>керування.</em>
          </h1>
          <form onSubmit={handleSubmit}>
            <label htmlFor="admin-password">Пароль адміністратора</label>
            <div className="admin-password">
              <input
                id="admin-password"
                type={showPassword ? "text" : "password"}
                value={password}
                onChange={(e) => {
                  setPassword(e.target.value);
                  setErrorMsg(null);
                }}
                autoComplete="current-password"
                required
                aria-invalid={!!errorMsg}
                aria-describedby={errorMsg ? "login-error" : undefined}
              />
              <button
                type="button"
                onClick={() => setShowPassword(!showPassword)}
                aria-label={showPassword ? "Сховати пароль" : "Показати пароль"}
              >
                {showPassword ? <EyeOff size={19} /> : <Eye size={19} />}
              </button>
            </div>
            {errorMsg && (
              <p id="login-error" role="alert">
                {errorMsg}
              </p>
            )}
            <button className="admin-submit" disabled={submitting || !password}>
              {submitting ? (
                <>
                  Входимо… <Loader2 className="animate-spin" size={20} />
                </>
              ) : (
                <>
                  Увійти <ArrowUpRight size={20} />
                </>
              )}
            </button>
          </form>
        </div>
        <KnowledgeArch />
      </main>
      <footer>
        Острозька академія{" "}
        <a href="/chat">
          Відкрити чат <ArrowUpRight size={15} />
        </a>
      </footer>
    </div>
  );
}
