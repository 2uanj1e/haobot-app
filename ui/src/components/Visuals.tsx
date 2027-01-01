import clsx from "clsx";
import type { ReactNode } from "react";
import type { Tone } from "../lib/format";

const barTone: Record<Tone, string> = { ok: "bg-fg", warn: "bg-warn", bad: "bg-bad", info: "bg-info", muted: "bg-subtle" };

// SignalBars draws 4 bars, `bars` of them lit, as a phone's status bar does.
export function SignalBars({ bars, tone, className, label }: { bars: number; tone: Tone; className?: string; label?: string }) {
  return (
    <span className={clsx("inline-flex items-end gap-[2px]", className)} role="img" aria-label={label ?? `信号 ${bars}/4 格`} title={label}>
      {[1, 2, 3, 4].map((i) => (
        <span key={i} className={clsx("w-[3px] rounded-[1px]", i <= bars ? barTone[tone] : "bg-line-strong")} style={{ height: `${i * 25}%` }} />
      ))}
    </span>
  );
}

// Scale places a value between a bad end and a good end, with the bounds
// that matter marked on the line.
export function Scale({ value, min, max, marks, tone }: { value: number | null; min: number; max: number; marks: number[]; tone: Tone }) {
  const at = (v: number) => `${Math.min(1, Math.max(0, (v - min) / (max - min))) * 100}%`;
  return (
    <div className="relative h-5" aria-hidden>
      <div className="absolute inset-x-0 top-2 h-1 rounded-full bg-line" />
      {value !== null && <div className={clsx("absolute top-2 left-0 h-1 rounded-full", barTone[tone])} style={{ width: at(value) }} />}
      {marks.map((m) => (
        <span key={m} className="absolute top-1 h-3 w-px bg-line-strong" style={{ left: at(m) }} />
      ))}
      {value !== null && <span className={clsx("absolute top-1 size-3 -translate-x-1/2 rounded-full ring-2 ring-panel", barTone[tone])} style={{ left: at(value) }} />}
    </div>
  );
}

// Meter is a thin horizontal bar of how full something is.
export function Meter({ value, max, warnAt = 0.8 }: { value: number; max: number; warnAt?: number }) {
  const ratio = max > 0 ? Math.min(1, value / max) : 0;
  return (
    <div className="h-1.5 w-full overflow-hidden rounded-full bg-line">
      <div className={clsx("h-full rounded-full", ratio >= warnAt ? "bg-warn" : "bg-accent")} style={{ width: `${ratio * 100}%` }} />
    </div>
  );
}

export interface Part {
  label: string;
  value: number;
  className: string; // the background of its share, listed in full
  onClick?: () => void;
}

// Shares splits one number into its parts: a bar cut in proportion, and under
// it what each piece is.
export function Shares({ title, unit, total, parts, empty }: { title: ReactNode; unit: string; total: number; parts: Part[]; empty: string }) {
  const shown = parts.filter((p) => p.value > 0);
  return (
    <div>
      <div className="flex items-baseline gap-1.5">
        <span className="text-[13px] text-muted">{title}</span>
        <span className="text-2xl font-semibold tracking-tight tabular-nums">{total}</span>
        <span className="text-[13px] text-muted">{unit}</span>
      </div>
      {total === 0 ? (
        <p className="mt-1 text-[13px] text-subtle">{empty}</p>
      ) : (
        <>
          <div className="mt-2 flex h-2.5 gap-[2px] overflow-hidden rounded-[3px]" aria-hidden>
            {shown.map((p) => (
              <span key={p.label} className={clsx("min-w-1.5", p.className)} style={{ flexGrow: p.value, flexBasis: 0 }} />
            ))}
          </div>
          <ul className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-[13px]">
            {shown.map((p) => {
              const text = (
                <>
                  <span className={clsx("size-2 rounded-[2px]", p.className)} />
                  <span className="text-muted">{p.label}</span>
                  <span className="font-medium tabular-nums">{p.value}</span>
                </>
              );
              return (
                <li key={p.label}>
                  {p.onClick ? (
                    <button type="button" onClick={p.onClick} className="flex items-center gap-1.5 rounded hover:underline">
                      {text}
                    </button>
                  ) : (
                    <span className="flex items-center gap-1.5">{text}</span>
                  )}
                </li>
              );
            })}
          </ul>
        </>
      )}
    </div>
  );
}
