import type { LucideIcon } from "lucide-react";
import type { ReactNode } from "react";
export function StatCard({
  icon: Icon,
  label,
  value,
}: {
  icon: LucideIcon;
  label: string;
  value: ReactNode;
}) {
  return (
    <dl className="admin-stat">
      <dt>
        {label}
        <Icon size={18} strokeWidth={1.6} />
      </dt>
      <dd>{value}</dd>
    </dl>
  );
}
