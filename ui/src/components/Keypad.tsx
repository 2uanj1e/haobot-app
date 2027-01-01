import clsx from "clsx";
import { useRef } from "react";

const keys: [string, string][] = [
  ["1", ""],
  ["2", "ABC"],
  ["3", "DEF"],
  ["4", "GHI"],
  ["5", "JKL"],
  ["6", "MNO"],
  ["7", "PQRS"],
  ["8", "TUV"],
  ["9", "WXYZ"],
  ["*", ""],
  ["0", "+"],
  ["#", ""],
];

// Keypad is a phone's keypad. As on one, holding 0 gives a +, where there is one.
export function Keypad({ onKey, small }: { onKey: (key: string) => void; small?: boolean }) {
  const hold = useRef(0);
  const held = useRef(false);
  const release = () => clearTimeout(hold.current);
  return (
    <div className={clsx("grid grid-cols-3 justify-items-center", small ? "gap-2" : "gap-x-6 gap-y-3")}>
      {keys.map(([k, letters]) => (
        <button
          key={k}
          type="button"
          aria-label={k}
          onPointerDown={() => {
            held.current = false;
            if (k !== "0" || small) return;
            hold.current = window.setTimeout(() => {
              held.current = true;
              onKey("+");
            }, 500);
          }}
          onPointerUp={release}
          onPointerLeave={release}
          onPointerCancel={release}
          onContextMenu={(e) => e.preventDefault()}
          onClick={() => {
            if (!held.current) onKey(k);
            held.current = false;
          }}
          className={clsx("flex flex-col items-center justify-center rounded-full bg-line leading-none transition hover:bg-line-strong active:bg-line-strong focus-visible:outline-2 focus-visible:outline-accent", small ? "size-14 text-xl" : "size-[72px] text-[28px]")}
        >
          {k}
          {!small && <span className="mt-1 h-2.5 text-[10px] font-semibold tracking-[0.14em]">{letters}</span>}
        </button>
      ))}
    </div>
  );
}
