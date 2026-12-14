import { MessageSquare, ThumbsUp, ThumbsDown, Ban } from "lucide-react";
import { StatCard } from "../../ui";
export function QueriesSummaryCards({
  total,
  positive,
  negative,
  blocked,
}: {
  total: number;
  positive: number;
  negative: number;
  blocked: number;
}) {
  return (
    <div className="admin-stats">
      <StatCard icon={MessageSquare} label="Усього запитів" value={total} />
      <StatCard icon={ThumbsUp} label="Позитивних" value={positive} />
      <StatCard icon={ThumbsDown} label="Негативних" value={negative} />
      <StatCard icon={Ban} label="Заблоковано" value={blocked} />
    </div>
  );
}
