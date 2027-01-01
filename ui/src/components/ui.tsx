import clsx from "clsx";
import { Check, ChevronDown, Copy, Loader2, X, type LucideIcon } from "lucide-react";
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
  useRef,
  useState,
  type ButtonHTMLAttributes,
  type InputHTMLAttributes,
  type Ref,
  type SelectHTMLAttributes,
  type ReactNode,
  type TextareaHTMLAttributes,
} from "react";
import type { Tone } from "../lib/format";

// ---------- Button ----------

// At most one filled button (primary, success or hangup) per view; ghost and
// danger are plain text for everything beside it.
type Variant = "primary" | "secondary" | "ghost" | "danger" | "success" | "hangup";

interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: Variant;
  size?: "sm" | "md" | "lg";
  icon?: LucideIcon;
  loading?: boolean;
}

const variants: Record<Variant, string> = {
  primary: "bg-accent-fill text-white hover:brightness-110",
  secondary: "bg-panel text-fg ring-1 ring-inset ring-line-strong hover:bg-panel-2",
  ghost: "text-accent hover:bg-accent/8",
  danger: "text-bad hover:bg-bad/8",
  success: "bg-ok-fill text-white hover:brightness-110",
  hangup: "bg-bad-fill text-white hover:brightness-110",
};

const sizes = {
  sm: "h-8 px-3 text-[13px] gap-1.5 rounded-md",
  md: "h-10 px-4 text-sm gap-2 rounded-md",
  lg: "h-11 px-5 text-[15px] gap-2 rounded-md",
};

export function Button({ variant = "secondary", size = "md", icon: Icon, loading, className, children, disabled, ...rest }: ButtonProps) {
  return (
    <button
      {...rest}
      disabled={disabled || loading}
      className={clsx(
        "inline-flex select-none items-center justify-center font-medium whitespace-nowrap transition duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent disabled:cursor-not-allowed disabled:opacity-50",
        variants[variant],
        sizes[size],
        className,
      )}
    >
      {loading ? <Loader2 className="size-4 animate-spin" /> : Icon ? <Icon className="size-4" /> : null}
      {children}
    </button>
  );
}

export function IconButton({ icon: Icon, label, accent, className, ref, ...rest }: ButtonHTMLAttributes<HTMLButtonElement> & { icon: LucideIcon; label: string; accent?: boolean; ref?: Ref<HTMLButtonElement> }) {
  return (
    <button
      {...rest}
      ref={ref}
      aria-label={label}
      title={label}
      className={clsx(
        "inline-flex size-9 items-center justify-center rounded-md transition hover:bg-panel-2 focus-visible:outline-2 focus-visible:outline-accent disabled:opacity-40",
        accent ? "text-accent" : "text-muted hover:text-fg",
        className,
      )}
    >
      <Icon className="size-[18px]" />
    </button>
  );
}

// ---------- Card ----------

export function Card({ className, children }: { className?: string; children: ReactNode }) {
  return <section className={clsx("overflow-hidden rounded-lg border border-line bg-panel", className)}>{children}</section>;
}

export function CardHeader({ title, subtitle, action }: { title: ReactNode; subtitle?: ReactNode; action?: ReactNode }) {
  return (
    <div className="flex items-center justify-between gap-3 px-5 pt-4">
      <div className="min-w-0">
        <h2 className="text-[17px] font-semibold tracking-tight">{title}</h2>
        {subtitle && <p className="text-[13px] text-muted">{subtitle}</p>}
      </div>
      {action && <div className="shrink-0">{action}</div>}
    </div>
  );
}

export function CardBody({ className, children }: { className?: string; children: ReactNode }) {
  return <div className={clsx("px-5 pt-4 pb-5", className)}>{children}</div>;
}

// Collapsible is a row that opens on demand, for settings and details that are
// rarely needed. Rows that follow each other share their dividing lines.
export function Collapsible({ title, subtitle, defaultOpen, children, className }: { title: ReactNode; subtitle?: ReactNode; defaultOpen?: boolean; children: ReactNode; className?: string }) {
  const [open, setOpen] = useState(!!defaultOpen);
  const id = useId();
  return (
    <div className={clsx("border-t border-line", className)}>
      <button type="button" aria-expanded={open} aria-controls={id} onClick={() => setOpen(!open)} className="group flex w-full items-center gap-3 py-3 text-left">
        <div className="min-w-0 flex-1">
          <div className="text-sm font-medium group-hover:text-accent">{title}</div>
          {subtitle && <div className="truncate text-xs text-muted">{subtitle}</div>}
        </div>
        <ChevronDown className={clsx("size-4 shrink-0 text-subtle transition", !open && "-rotate-90")} />
      </button>
      {open && (
        <div id={id} className="space-y-4 pt-1 pb-5">
          {children}
        </div>
      )}
    </div>
  );
}

// ---------- Badge / status ----------

const toneClass: Record<Tone, string> = {
  ok: "bg-ok/10 text-ok",
  warn: "bg-warn/10 text-warn",
  bad: "bg-bad/10 text-bad",
  info: "bg-info/10 text-info",
  muted: "bg-line text-muted",
};

// toneText colours a word that says how something is doing.
export const toneText: Record<Tone, string> = { ok: "text-ok", warn: "text-warn", bad: "text-bad", info: "text-info", muted: "text-subtle" };

// Badge marks what is out of the ordinary. What is normal gets none.
export function Badge({ tone = "muted", children, className }: { tone?: Tone; children: ReactNode; className?: string }) {
  return <span className={clsx("inline-flex shrink-0 items-center rounded px-1.5 py-0.5 text-[11px] leading-4 font-medium", toneClass[tone], className)}>{children}</span>;
}

const dotTone: Record<Tone, string> = { ok: "bg-ok", warn: "bg-warn", bad: "bg-bad", info: "bg-info", muted: "bg-subtle" };

export function Dot({ tone, className }: { tone: Tone; className?: string }) {
  return <span className={clsx("inline-block size-2 shrink-0 rounded-full", dotTone[tone], className)} />;
}

// Count is an unread or missed count.
export function Count({ n, tone = "info", className }: { n: number; tone?: "info" | "bad"; className?: string }) {
  return <span className={clsx("min-w-5 shrink-0 rounded-full px-1.5 text-center text-[11px] leading-5 font-semibold text-white tabular-nums", tone === "bad" ? "bg-bad-fill" : "bg-accent-fill", className)}>{n > 99 ? "99+" : n}</span>;
}

// ---------- Form controls ----------

export function Field({ label, hint, error, children, htmlFor }: { label: ReactNode; hint?: ReactNode; error?: string; children: ReactNode; htmlFor?: string }) {
  return (
    <div className="space-y-1.5">
      <label htmlFor={htmlFor} className="block text-[13px] font-medium text-fg">
        {label}
      </label>
      {children}
      {error ? <p className="text-xs text-bad">{error}</p> : hint ? <p className="text-xs text-muted">{hint}</p> : null}
    </div>
  );
}

const inputClass =
  "w-full rounded-md bg-panel px-3 text-sm text-fg ring-1 ring-inset ring-line-strong outline-none placeholder:text-subtle transition focus:ring-2 focus:ring-accent disabled:bg-panel-2 disabled:opacity-70";

export function Input({ className, ...rest }: InputHTMLAttributes<HTMLInputElement>) {
  return <input {...rest} className={clsx(inputClass, "h-10", className)} />;
}

export function Textarea({ className, ...rest }: TextareaHTMLAttributes<HTMLTextAreaElement>) {
  return <textarea {...rest} className={clsx(inputClass, "min-h-24 py-2.5 leading-relaxed", className)} />;
}

export function Select({ className, children, ...rest }: SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <select {...rest} className={clsx(inputClass, "select h-10 pr-8", className)}>
      {children}
    </select>
  );
}

export function Switch({ checked, onChange, disabled, label }: { checked: boolean; onChange: (v: boolean) => void; disabled?: boolean; label?: string }) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={clsx(
        "relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent disabled:opacity-50",
        checked ? "bg-ok-fill" : "bg-line-strong",
      )}
    >
      <span className={clsx("inline-block size-5 rounded-full bg-white transition", checked ? "translate-x-5" : "translate-x-0.5")} />
    </button>
  );
}

export function Segmented<T extends string>({ value, onChange, options, size = "md", label, className }: { value: T; onChange: (v: T) => void; options: { value: T; label: ReactNode; title?: string }[]; size?: "sm" | "md"; label?: string; className?: string }) {
  return (
    <div role="group" aria-label={label} className={clsx("inline-flex max-w-full flex-wrap rounded-md bg-line p-0.5", className)}>
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          aria-pressed={value === o.value}
          aria-label={o.title}
          title={o.title}
          onClick={() => onChange(o.value)}
          className={clsx(
            "inline-flex shrink-0 grow items-center justify-center gap-1.5 rounded font-medium whitespace-nowrap transition focus-visible:outline-2 focus-visible:outline-accent",
            size === "sm" ? "h-7 px-2.5 text-[13px]" : "h-8 px-3.5 text-sm",
            value === o.value ? "bg-raised text-fg" : "text-muted hover:text-fg",
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

// Radio is the mark in front of one of several choices.
export function Radio({ on }: { on: boolean }) {
  return (
    <span aria-hidden className={clsx("flex size-[18px] shrink-0 items-center justify-center rounded-full ring-inset", on ? "bg-accent-fill" : "ring-[1.5px] ring-line-strong")}>
      {on && <span className="size-2 rounded-full bg-white" />}
    </span>
  );
}

export interface Choice {
  value: string;
  label: string;
  note?: string;
}

// Choices lays the options out to press one, where a menu would hide them.
export function Choices({ label, options, value, onChange, className }: { label: string; options: Choice[]; value: string; onChange: (v: string) => void; className?: string }) {
  return (
    <div role="radiogroup" aria-label={label} className={clsx("grid grid-cols-2 gap-2 sm:grid-cols-4", className)}>
      {options.map((o) => {
        const on = o.value === value;
        return (
          <button
            key={o.value}
            type="button"
            role="radio"
            aria-checked={on}
            onClick={() => onChange(o.value)}
            className={clsx("min-w-0 rounded-md px-3 py-2 text-left ring-inset transition focus-visible:outline-2 focus-visible:outline-accent", on ? "ring-2 ring-accent" : "ring-1 ring-line-strong hover:bg-panel-2")}
          >
            <span className={clsx("block truncate text-sm", on && "font-medium")}>{o.label}</span>
            {o.note && <span className="block truncate text-xs text-muted">{o.note}</span>}
          </button>
        );
      })}
    </div>
  );
}

// CheckChip is one of several things that can each be on.
export function CheckChip({ checked, onChange, icon: Icon, title, children }: { checked: boolean; onChange: () => void; icon?: LucideIcon; title?: string; children: ReactNode }) {
  const Mark = checked ? Check : Icon;
  return (
    <button
      type="button"
      role="checkbox"
      aria-checked={checked}
      title={title}
      onClick={onChange}
      className={clsx("inline-flex h-9 items-center gap-1.5 rounded-md px-3 text-sm ring-inset transition focus-visible:outline-2 focus-visible:outline-accent", checked ? "bg-accent/10 font-medium text-accent" : "text-muted ring-1 ring-line-strong hover:bg-panel-2")}
    >
      {Mark && <Mark className="size-4" />}
      {children}
    </button>
  );
}

// SwitchRow is one setting that is on or off.
export function SwitchRow({ label, hint, checked, onChange, disabled }: { label: string; hint?: ReactNode; checked: boolean; onChange: (v: boolean) => void; disabled?: boolean }) {
  return (
    <div className="flex items-center justify-between gap-4 py-3">
      <div className="min-w-0">
        <p className="text-sm">{label}</p>
        {hint && <p className="text-[13px] text-muted">{hint}</p>}
      </div>
      <Switch checked={checked} onChange={onChange} disabled={disabled} label={label} />
    </div>
  );
}

// Outcome tells how a test or a save went.
export function Outcome({ result }: { result: { ok: boolean; text: string } | null }) {
  if (!result) return null;
  return (
    <p role="status" className={clsx("text-[13px]", result.ok ? "text-ok" : "text-bad")}>
      {result.text}
    </p>
  );
}

// PinInput keeps only digits.
export function PinInput({ value, onChange, maxLength = 8, ...rest }: Omit<InputHTMLAttributes<HTMLInputElement>, "onChange" | "value"> & { value: string; onChange: (v: string) => void }) {
  return (
    <Input
      {...rest}
      type="password"
      inputMode="numeric"
      autoComplete="off"
      value={value}
      maxLength={maxLength}
      onChange={(e) => onChange(e.target.value.replace(/\D/g, ""))}
      className="font-mono tracking-[0.4em] placeholder:font-sans placeholder:tracking-normal"
    />
  );
}

// ---------- Misc ----------

export function Spinner({ className }: { className?: string }) {
  return <Loader2 className={clsx("size-5 animate-spin text-muted", className)} />;
}

export function Empty({ icon: Icon, title, children }: { icon: LucideIcon; title: string; children?: ReactNode }) {
  return (
    <div className="flex flex-col items-center justify-center px-6 py-14 text-center">
      <Icon className="mb-3 size-7 text-subtle" strokeWidth={1.5} />
      <p className="font-medium">{title}</p>
      {children && <div className="mt-1 max-w-sm text-sm text-muted">{children}</div>}
    </div>
  );
}

export function KV({ label, value, mono, hint }: { label: ReactNode; value: ReactNode; mono?: boolean; hint?: ReactNode }) {
  return (
    <div className="flex items-start justify-between gap-4 py-2.5">
      <dt className="shrink-0 text-[13px] text-muted">{label}</dt>
      <dd className={clsx("min-w-0 text-right text-[13px] break-all", mono && "font-mono")}>
        {value === "" || value === null || value === undefined ? <span className="text-subtle">—</span> : value}
        {hint && <div className="mt-0.5 text-xs text-subtle">{hint}</div>}
      </dd>
    </div>
  );
}

export function CopyButton({ text, label = "复制", className, size = "sm" }: { text: string; label?: string; className?: string; size?: "sm" | "md" }) {
  const [done, setDone] = useState(false);
  const toast = useToast();
  return (
    <Button
      size={size}
      variant="secondary"
      className={className}
      icon={done ? Check : Copy}
      onClick={async (e) => {
        e.stopPropagation();
        try {
          await navigator.clipboard.writeText(text);
          setDone(true);
          setTimeout(() => setDone(false), 1500);
        } catch {
          toast.error("复制失败，请手动选择文字复制");
        }
      }}
    >
      {done ? "已复制" : label}
    </Button>
  );
}

export function Alert({ tone, title, children, action, icon: Icon }: { tone: Tone; title: ReactNode; children?: ReactNode; action?: ReactNode; icon?: LucideIcon }) {
  return (
    <div className={clsx("flex flex-col gap-3 rounded-md px-4 py-3 sm:flex-row sm:items-center", toneClass[tone])}>
      <div className="flex min-w-0 flex-1 items-start gap-3">
        {Icon && <Icon className="mt-0.5 size-5 shrink-0" />}
        <div className="min-w-0">
          <p className="text-sm font-semibold">{title}</p>
          {children && <div className="mt-0.5 text-[13px] text-fg/80">{children}</div>}
        </div>
      </div>
      {action && <div className="shrink-0">{action}</div>}
    </div>
  );
}

// ---------- Modal ----------

export function Modal({ open, onClose, title, description, children, footer, size = "md" }: { open: boolean; onClose: () => void; title: ReactNode; description?: ReactNode; children?: ReactNode; footer?: ReactNode; size?: "md" | "lg" }) {
  const titleId = useId();
  const panel = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", onKey);
    const first = panel.current?.querySelector<HTMLElement>("input, select, textarea, button[data-autofocus]");
    first?.focus();
    return () => window.removeEventListener("keydown", onKey);
  }, [open, onClose]);
  if (!open) return null;
  return (
    // m-0: the page may space its children apart, and this is one of them.
    <div className="fixed inset-0 z-50 m-0! flex items-end justify-center p-0 sm:items-center sm:p-4" role="dialog" aria-modal="true" aria-labelledby={titleId}>
      <div className="absolute inset-0 bg-black/40" onClick={onClose} />
      {/* At most the viewport's height: the title and buttons stay, the body scrolls. */}
      <div ref={panel} className={clsx("animate-in relative flex max-h-[92dvh] w-full flex-col rounded-t-lg bg-panel shadow-float ring-1 ring-line sm:max-h-[calc(100dvh-2rem)] sm:rounded-lg", size === "lg" ? "max-w-2xl" : "max-w-md")}>
        <div className="flex shrink-0 items-start justify-between gap-4 px-6 pt-6">
          <div>
            <h3 id={titleId} className="text-lg font-semibold tracking-tight">
              {title}
            </h3>
            {description && <div className="mt-1.5 text-sm text-muted">{description}</div>}
          </div>
          <IconButton icon={X} label="关闭" onClick={onClose} className="-mt-1 -mr-2" />
        </div>
        {children && <div className="min-h-0 space-y-4 overflow-y-auto overscroll-contain px-6 pt-5 pb-1">{children}</div>}
        <div className="flex shrink-0 flex-col-reverse gap-2 px-6 pt-5 pb-6 sm:flex-row sm:justify-end">{footer}</div>
      </div>
    </div>
  );
}

// ConfirmModal asks before a dangerous or irreversible action.
export function ConfirmModal({ open, onClose, onConfirm, title, description, confirmLabel = "确认", danger, loading }: { open: boolean; onClose: () => void; onConfirm: () => void; title: ReactNode; description?: ReactNode; confirmLabel?: string; danger?: boolean; loading?: boolean }) {
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={title}
      description={description}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            取消
          </Button>
          <Button variant={danger ? "hangup" : "primary"} onClick={onConfirm} loading={loading} data-autofocus>
            {confirmLabel}
          </Button>
        </>
      }
    />
  );
}

// ---------- Toasts ----------

interface ToastItem {
  id: number;
  tone: "ok" | "bad" | "info";
  text: string;
}

interface ToastApi {
  ok: (text: string) => void;
  error: (text: string) => void;
  info: (text: string) => void;
}

const ToastContext = createContext<ToastApi | null>(null);

export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([]);
  const push = useCallback((tone: ToastItem["tone"], text: string) => {
    const id = Date.now() + Math.random();
    setItems((xs) => [...xs.slice(-3), { id, tone, text }]);
    setTimeout(() => setItems((xs) => xs.filter((x) => x.id !== id)), tone === "bad" ? 6000 : 3500);
  }, []);
  const apiRef = useRef<ToastApi>({ ok: (t) => push("ok", t), error: (t) => push("bad", t), info: (t) => push("info", t) });
  return (
    <ToastContext.Provider value={apiRef.current}>
      {children}
      <div className="pointer-events-none fixed inset-x-0 bottom-20 z-[60] flex flex-col items-center gap-2 px-4 lg:bottom-6" aria-live="polite">
        {items.map((t) => (
          <div
            key={t.id}
            className="animate-in pointer-events-auto flex max-w-md items-center gap-2.5 rounded-lg bg-panel px-4 py-3 text-sm shadow-float ring-1 ring-line"
          >
            <Dot tone={t.tone === "bad" ? "bad" : t.tone === "ok" ? "ok" : "info"} />
            <span>{t.text}</span>
          </div>
        ))}
      </div>
    </ToastContext.Provider>
  );
}

export function useToast(): ToastApi {
  const ctx = useContext(ToastContext);
  if (!ctx) throw new Error("useToast outside ToastProvider");
  return ctx;
}

// PeerAvatar is a contact's photo or an organisation's logo.
export function PeerAvatar({ src, size = "md", className }: { src: string; size?: "sm" | "md" | "lg" | "xl" | "2xl"; className?: string }) {
  const sizes = { sm: "size-8", md: "size-10", lg: "size-12", xl: "size-14", "2xl": "size-20" };
  return <img src={src} alt="" loading="lazy" draggable={false} className={clsx("shrink-0 rounded-full bg-white object-cover ring-1 ring-line", sizes[size], className)} />;
}
