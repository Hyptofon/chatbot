import { useCallback, useEffect, useState } from "react";
import { fetchAudit, type AuditResponse } from "../../api";

const PAGE_SIZE = 20;

export function useAudit() {
  const [data, setData] = useState<AuditResponse | null>(null);
  const [failed, setFailed] = useState(false);
  const [loading, setLoading] = useState(true);
  const [page, setPage] = useState(0);

  const load = useCallback(async (offset: number) => {
    setFailed(false);
    setLoading(true);
    try {
      const res = await fetchAudit(offset, PAGE_SIZE);
      setData(res);
    } catch (e) {
      setFailed(true);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    load(page * PAGE_SIZE);
  }, [load, page]);

  const totalPages = data ? Math.ceil(data.total / PAGE_SIZE) : 0;

  const reload = () => load(page * PAGE_SIZE);

  return {
    failed,
    data,
    loading,
    page,
    setPage,
    totalPages,
    reload,
  };
}
