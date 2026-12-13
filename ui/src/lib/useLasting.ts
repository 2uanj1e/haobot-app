import { useLayoutEffect, useState } from "react";

// useLasting reports whether on has been true for ms without a break.
export function useLasting(on: boolean, ms: number): boolean {
  const [elapsed, setElapsed] = useState(false);

  useLayoutEffect(() => {
    setElapsed(false);
    if (!on) return;
    const timer = window.setTimeout(() => setElapsed(true), ms);
    return () => window.clearTimeout(timer);
  }, [on, ms]);

  return on && elapsed;
}
