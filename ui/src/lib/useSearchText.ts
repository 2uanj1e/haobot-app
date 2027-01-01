import { useEffect, useRef, useState } from "react";

// useSearchText is the text of a search box whose query is kept in the address.
// What is typed is written there after a short pause; when the address changes
// by itself, as going back does, the box follows.
export function useSearchText(q: string, write: (q: string) => void) {
  const [text, setText] = useState(q);
  const known = useRef(q);
  const latest = useRef(write);
  latest.current = write; // the address may change again before the pause is over
  useEffect(() => {
    if (text === known.current) return;
    const t = setTimeout(() => {
      known.current = text;
      latest.current(text);
    }, 300);
    return () => clearTimeout(t);
  }, [text]);
  useEffect(() => {
    if (q === known.current) return;
    known.current = q;
    setText(q);
  }, [q]);
  return [text, setText] as const;
}
