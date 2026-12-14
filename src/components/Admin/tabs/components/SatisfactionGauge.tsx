import type { FeedbackStat } from "../../api";
import { GlassCard } from "../../ui";
export function SatisfactionGauge({ fb }: { fb: FeedbackStat | null }) {
  return (
    <GlassCard title="Оцінки відповідей">
      {fb?.total ? (
        <>
          <div className="flex justify-between gap-4 text-sm">
            <span>Позитивних · {fb.positive}</span>
            <span>Негативних · {fb.negative}</span>
          </div>
          <div className="my-4 h-2 bg-muted">
            <div
              className="h-full bg-primary"
              style={{ width: fb.ratio * 100 + "%" }}
            />
          </div>
          <p className="text-xs text-muted-foreground">
            {Math.round(fb.ratio * 100)}% позитивних оцінок
          </p>
        </>
      ) : (
        <p className="text-sm text-muted-foreground">Оцінок поки немає.</p>
      )}
    </GlassCard>
  );
}
