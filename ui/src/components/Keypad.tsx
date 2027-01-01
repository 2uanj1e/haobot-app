import clsx from "clsx";
import { useEffect, useRef, useState } from "react";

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
          {/* The font draws its star high, as if after a word. */}
          {k === "*" ? <span className="translate-y-[0.19em]">*</span> : k}
          {!small && <span className="mt-1 h-2.5 text-[10px] font-semibold tracking-[0.14em]">{letters}</span>}
        </button>
      ))}
    </div>
  );
}

// TonePad is the keypad of a call that is up; send says whether the key got
// through. What was pressed may be a password: it shows above the keys, is kept
// nowhere, and is gone with the pad.
export function TonePad({ send }: { send: (key: string) => Promise<boolean> }) {
  const [pressed, setPressed] = useState<{ key: string }[]>([]);
  const last = useRef<Promise<void>>(Promise.resolve());
  const press = (key: string) => {
    const one = { key };
    setPressed((all) => [...all, one]);
    // One after the other: requests on their way together may change places.
    last.current = last.current.then(async () => {
      if (!(await send(key))) setPressed((all) => all.filter((p) => p !== one));
    });
  };

  const onType = useRef(press);
  onType.current = press;
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.repeat || e.metaKey || e.ctrlKey || e.altKey || !/^[\d*#]$/.test(e.key)) return;
      if (e.target instanceof Element && e.target.closest("input, textarea, select, [contenteditable]")) return;
      onType.current(e.key);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const digits = pressed.map((p) => p.key).join("");
  return (
    <>
      <p className="mb-2 h-7 px-1 text-right text-lg leading-7 tabular-nums">{digits.length > 16 ? `…${digits.slice(-15)}` : digits}</p>
      <Keypad small onKey={press} />
    </>
  );
}
