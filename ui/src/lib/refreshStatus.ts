import type { QueryClient } from "@tanstack/react-query";

const status = { queryKey: ["status"] };
let next: Promise<void> | undefined;

// refreshStatus reads the status after an event. It leaves a request under way
// alone: during a call the events come faster than a slow connection answers,
// and with each one starting over the page would hear nothing at all. What
// happened since that request was sent is read by one more after it.
export function refreshStatus(qc: QueryClient): Promise<void> {
  // One that failed only waits for its next try, in a hidden page for long.
  const underWay = qc.isFetching({ ...status, predicate: (q) => !q.state.fetchFailureCount });
  if (!underWay) return qc.invalidateQueries(status);
  return (next ??= qc.refetchQueries(status, { cancelRefetch: false }).then(() => {
    next = undefined;
    return qc.invalidateQueries(status, { cancelRefetch: false });
  }));
}
