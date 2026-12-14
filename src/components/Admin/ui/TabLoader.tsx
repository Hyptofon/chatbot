import { Loader2 } from "lucide-react";
export function TabLoader() {
  return (
    <div role="status" className="admin-failure text-muted-foreground">
      <Loader2 className="animate-spin motion-reduce:animate-none" />
      Завантаження…
    </div>
  );
}
export function LoadError({ retry }: { retry: () => void }) {
  return (
    <div className="admin-failure" role="alert">
      <p>Не вдалося завантажити дані.</p>
      <button onClick={retry}>Спробувати ще раз</button>
    </div>
  );
}
