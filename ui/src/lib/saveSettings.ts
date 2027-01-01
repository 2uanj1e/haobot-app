import type { QueryClient, QueryKey } from "@tanstack/react-query";

let last: Promise<unknown> = Promise.resolve();

// saveSettings changes settings as the gateway has them at that moment. It takes
// them whole, so ones read a while ago would undo what a phone, or the change
// before this one, has saved since. One runs after the other.
export function saveSettings<T>(qc: QueryClient, query: { queryKey: QueryKey; queryFn: () => Promise<T> }, put: (saved: T) => Promise<T>): Promise<T> {
  const { queryKey } = query;
  const run = last.then(async () => {
    let next: T;
    try {
      await qc.cancelQueries({ queryKey }); // it may be from before the last save
      next = await put(await qc.fetchQuery({ ...query, staleTime: 0 }));
      await qc.cancelQueries({ queryKey });
      qc.setQueryData(queryKey, next);
    } catch (e) {
      void qc.invalidateQueries({ queryKey });
      throw e;
    }
    // The page hears of new data in a timeout. Only then may a form let go of
    // what was typed, or the old value would show for a moment.
    await new Promise((resolve) => setTimeout(resolve));
    return next;
  });
  last = run.catch(() => {});
  return run;
}
