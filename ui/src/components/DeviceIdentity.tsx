import clsx from "clsx";
import type { ReactNode } from "react";
import type { DeviceStatus } from "../lib/api";
import { useStatus } from "../lib/hooks";
import { cardMark, deviceHealth, deviceSubtitle, knownDevices } from "../lib/devices";
import { toneText } from "./ui";

// CardDot is a card's number on its colour.
export function CardDot({ id, size = "md", className }: { id: string; size?: "sm" | "md" | "lg"; className?: string }) {
  const { data: status } = useStatus();
  const mark = cardMark(status, id);
  return (
    <span
      className={clsx(
        "inline-flex shrink-0 items-center justify-center rounded-full font-semibold text-white tabular-nums",
        mark?.color.disc ?? "bg-subtle",
        size === "sm" && "size-4 text-[10px]",
        size === "md" && "size-6 text-[13px]",
        size === "lg" && "size-8 text-base",
        className,
      )}
      aria-hidden
    >
      {mark?.number ?? "?"}
    </span>
  );
}

// CardName says which card something came through. With one card there is
// nothing to tell apart. short leaves only the number on a phone.
export function CardName({ id, short, className }: { id: string; short?: boolean; className?: string }) {
  const { data: status } = useStatus();
  const cards = knownDevices(status);
  if (cards.length < 2) return null;
  const d = cards.find((x) => x.id === id);
  return (
    <span className={clsx("inline-flex items-center gap-1 text-xs text-muted", short ? "shrink-0" : "min-w-0", className)} title={d?.name}>
      <CardDot id={id} size="sm" />
      <span className={clsx("truncate", short && "max-sm:sr-only")}>{d?.name ?? (id ? `设备 ${id.slice(-4)}` : "未知设备")}</span>
    </span>
  );
}

// HealthText names what is wrong with a card; a card in order needs no word.
export function HealthText({ d, className }: { d: DeviceStatus; className?: string }) {
  const health = deviceHealth(d);
  if (health.tone === "ok") return null;
  return <span className={clsx("shrink-0 text-[13px] font-medium", toneText[health.tone], className)}>{health.label}</span>;
}

// DeviceIdentity names a device everywhere a setting belongs to one.
export function DeviceIdentity({ d, extra }: { d: DeviceStatus; extra?: string }) {
  return (
    <div className="flex min-w-0 items-center gap-3">
      <CardDot id={d.id} />
      <div className="min-w-0">
        <div className="flex items-baseline gap-2">
          <span className="truncate text-[15px] font-semibold">{d.name}</span>
          <HealthText d={d} />
        </div>
        <p className="truncate text-xs text-muted tabular-nums">{[deviceSubtitle(d), extra].filter(Boolean).join(" · ")}</p>
      </div>
    </div>
  );
}

// CardPicker chooses among SIM cards by showing them.
export function CardPicker({ devices, value, onChange, label, note, className }: { devices: DeviceStatus[]; value: string; onChange: (id: string) => void; label: string; note?: (d: DeviceStatus) => ReactNode; className?: string }) {
  const { data: status } = useStatus();
  return (
    <div role="radiogroup" aria-label={label} className={clsx("grid gap-2", devices.length > 1 && "grid-cols-2", className)}>
      {devices.map((d) => {
        const on = d.id === value;
        const health = deviceHealth(d);
        const extra = health.tone === "ok" ? (note?.(d) ?? d.identity.number) : health.label;
        return (
          <button
            key={d.id}
            type="button"
            role="radio"
            aria-checked={on}
            onClick={() => onChange(d.id)}
            className={clsx("sim flex min-w-0 items-center gap-2 py-2 pr-5 pl-2.5 text-left outline-none focus-visible:bg-panel-2", on ? clsx("[--edge:2px]", cardMark(status, d.id)?.color.line) : "text-muted hover:text-fg")}
          >
            <CardDot id={d.id} className={clsx(!on && "opacity-50")} />
            <span className="min-w-0">
              <span className="block truncate text-sm font-medium">{d.name}</span>
              {extra && <span className={clsx("block truncate text-xs tabular-nums", health.tone === "ok" ? "text-muted" : toneText[health.tone])}>{extra}</span>}
            </span>
          </button>
        );
      })}
    </div>
  );
}
