import { useState } from "react";
import type { DailyStat } from "../../api";
import { GlassCard } from "../../ui";

export function DailyQueriesChart({ daily }: { daily: DailyStat[] }) {
  const [index, setIndex] = useState<number | null>(null);
  if (!daily.length)
    return (
      <GlassCard title="Запити за днями">
        <p className="py-12 text-center text-sm text-muted-foreground">
          За цей період запитів ще немає.
        </p>
      </GlassCard>
    );
  const selected = daily[index ?? daily.length - 1] ?? daily[daily.length - 1];
  const step = Math.max(
    1,
    Math.ceil(Math.max(...daily.map((d) => d.total_queries)) / 4),
  );
  const interval = Math.ceil(daily.length / 5);
  return (
    <GlassCard
      title="Запити за днями"
      action={
        <output className="text-sm text-primary">
          {selected.date} · <strong>{selected.total_queries}</strong>
        </output>
      }
    >
      <div
        className="admin-chart"
        role="group"
        aria-label="Кількість запитів за датою"
      >
        {[0, 1, 2, 3, 4].map((n) => (
          <div className="rule" key={n} style={{ bottom: n * 25 + "%" }}>
            <small>{step * n}</small>
          </div>
        ))}
        {daily.map((d, i) => (
          <button
            key={d.date}
            aria-pressed={selected === d}
            aria-label={d.date + ", запитів " + d.total_queries}
            onPointerEnter={() => setIndex(i)}
            onFocus={() => setIndex(i)}
            onClick={() => setIndex(i)}
          >
            <i style={{ height: (d.total_queries / step) * 25 + "%" }} />
            {i % interval === 0 && (
              <small>
                {d.date.slice(5, 10).split("-").reverse().join(".")}
              </small>
            )}
          </button>
        ))}
      </div>
    </GlassCard>
  );
}
