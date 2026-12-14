import { Users } from "lucide-react";
import type { TopQuery } from "../../api";
import { Badge, GlassCard } from "../../ui";

interface TopQueriesListProps {
  topQ: TopQuery[];
}

export function TopQueriesList({ topQ }: TopQueriesListProps) {
  return (
    <GlassCard title="Найчастіші запити" icon={Users}>
      {topQ.length === 0 ? (
        <div className="flex h-36 flex-col items-center justify-center rounded-xl border border-dashed border-border/70 bg-muted/15 px-4 text-center">
          <p className="text-xs font-medium text-foreground">
            Запитів ще немає
          </p>
          <p className="mt-1 text-[11px] text-muted-foreground">
            Найпопулярніші питання користувачів з'являться тут після діалогів.
          </p>
        </div>
      ) : (
        <div className="space-y-0">
          {topQ.slice(0, 6).map((q, i) => (
            <div
              key={q.query_text}
              className="flex items-center gap-3 border-b border-border/50 py-2.5 last:border-0"
            >
              <span className="flex h-6 w-6 shrink-0 items-center justify-center rounded-md bg-muted text-[10px] font-bold text-muted-foreground border border-border">
                {i + 1}
              </span>
              <span
                className="flex-1 truncate font-medium text-[13px] text-foreground"
                title={q.query_text}
              >
                {q.query_text}
              </span>
              <Badge>{q.count}×</Badge>
            </div>
          ))}
        </div>
      )}
    </GlassCard>
  );
}
