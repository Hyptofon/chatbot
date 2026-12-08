import { useState, type FormEvent } from "react";
import { AlertTriangle, ArrowLeft, Eye, EyeOff, Lock, Loader2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { motion } from "motion/react";
import { loginWithPassword } from "./api";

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
    } catch (err: any) {
      setErrorMsg(err?.message || "Невірний пароль");
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="relative flex min-h-screen items-center justify-center bg-background text-foreground px-4 overflow-hidden transition-colors duration-200">
      <div className="pointer-events-none absolute inset-0 z-[1]">
        <div className="absolute left-1/2 top-1/4 h-[500px] w-[500px] -translate-x-1/2 -translate-y-1/2 rounded-full bg-blue-600/[0.07] blur-[100px]" />
      </div>

      <motion.div
        initial={{ opacity: 0, y: 24, scale: 0.96 }}
        animate={{ opacity: 1, y: 0, scale: 1 }}
        transition={{ duration: 0.45 }}
        className="relative z-10 w-full max-w-sm"
      >
        <div className="relative overflow-hidden rounded-3xl border border-border bg-card p-8 text-center backdrop-blur-2xl shadow-xl text-card-foreground">
          <div className="mx-auto mb-5 flex h-14 w-14 items-center justify-center rounded-2xl bg-primary/10 text-primary ring-1 ring-primary/20">
            <Lock size={26} strokeWidth={1.75} />
          </div>

          <h1 className="mb-1 text-2xl font-bold tracking-tight text-foreground">
            Вхід в адмін-панель
          </h1>
          <p className="mb-6 text-xs leading-relaxed text-muted-foreground">
            Введіть пароль адміністратора для керування чат-ботом.
          </p>

          <form onSubmit={handleSubmit} className="space-y-4 text-left">
            <div className="relative">
              <input
                type={showPassword ? "text" : "password"}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder="Пароль"
                autoFocus
                required
                className="w-full rounded-xl border border-input bg-background px-4 py-2.5 pr-10 text-sm text-foreground placeholder:text-muted-foreground outline-none focus:border-primary focus:ring-2 focus:ring-primary/20"
              />
              <button
                type="button"
                onClick={() => setShowPassword((v) => !v)}
                aria-label={showPassword ? "Сховати пароль" : "Показати пароль"}
                className="absolute right-3 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground cursor-pointer"
              >
                {showPassword ? <EyeOff size={16} /> : <Eye size={16} />}
              </button>
            </div>

            <Button
              type="submit"
              size="lg"
              disabled={submitting || !password}
              className="w-full rounded-xl bg-primary text-primary-foreground font-medium shadow-md hover:bg-primary/90 transition-all cursor-pointer"
            >
              {submitting ? (
                <>
                  <Loader2 className="mr-2 h-4 w-4 animate-spin" />
                  Вхід...
                </>
              ) : (
                "Увійти"
              )}
            </Button>

            {errorMsg && (
              <div className="flex items-start gap-2.5 rounded-xl border border-destructive/30 bg-destructive/10 p-3 text-left">
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-destructive" />
                <p className="text-xs leading-relaxed text-destructive font-medium">
                  {errorMsg}
                </p>
              </div>
            )}
          </form>
        </div>

        <div className="mt-6 text-center">
          <a
            href="/"
            className="inline-flex items-center gap-1.5 text-xs font-medium text-muted-foreground hover:text-foreground transition-colors"
          >
            <ArrowLeft size={14} />
            Повернутися до чат-бота
          </a>
        </div>
      </motion.div>
    </div>
  );
}
