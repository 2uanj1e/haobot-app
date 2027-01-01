import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type Status } from "./api";
import { refreshStatus } from "./refreshStatus";

export function useStatus() {
  return useQuery({ queryKey: ["status"], queryFn: () => api.get<Status>("/api/status"), refetchInterval: 30000 });
}

// useOutdated reports whether the status on screen is older than polling would
// leave it: the gateway does not answer.
export function useOutdated(): boolean {
  const { isError, dataUpdatedAt } = useStatus();
  const now = useNow();
  return isError || (dataUpdatedAt > 0 && now - dataUpdatedAt > 90000);
}

// useLiveUpdates listens to the agent's event stream and refetches whatever
// changed. It reports whether the stream is connected.
export function useLiveUpdates(enabled: boolean): boolean {
  const qc = useQueryClient();
  const [live, setLive] = useState(false);
  useEffect(() => {
    if (!enabled) return;
    const es = new EventSource("/api/stream");
    es.onopen = () => setLive(true);
    es.onerror = () => setLive(false);
    es.addEventListener("status", () => refreshStatus(qc));
    es.addEventListener("messages", () => {
      for (const key of ["messages", "message", "conversations", "thread", "activity"]) qc.invalidateQueries({ queryKey: [key] });
      refreshStatus(qc);
    });
    es.addEventListener("events", () => qc.invalidateQueries({ queryKey: ["events"] }));
    es.addEventListener("calls", () => {
      qc.invalidateQueries({ queryKey: ["calls"] });
      refreshStatus(qc);
      qc.invalidateQueries({ queryKey: ["activity"] });
      qc.invalidateQueries({ queryKey: ["callbacks"] });
    });
    return () => {
      es.close();
      setLive(false);
    };
  }, [enabled, qc]);
  return live;
}

// useNow re-renders every interval so relative times stay fresh.
export function useNow(intervalMs = 30000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), intervalMs);
    return () => clearInterval(id);
  }, [intervalMs]);
  return now;
}
