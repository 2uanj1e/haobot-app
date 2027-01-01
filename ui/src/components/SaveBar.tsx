import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { useBlocker, type Location } from "react-router-dom";
import { Button, ConfirmModal, Outcome, useToast } from "./ui";

interface Actions {
  save: () => Promise<void>;
  discard: () => void;
}

interface Draft {
  error: string;
  actions: RefObject<Actions>;
}

const Drafts = createContext<(draft: Draft) => () => void>(() => () => {});

// UnsavedChanges has one bar for the forms inside that have changes, and asks
// before a page with any is left. stays tells which addresses do not leave it.
export function UnsavedChanges({ children, stays }: { children: ReactNode; stays: (to: Location) => boolean }) {
  const [drafts, setDrafts] = useState<Draft[]>([]);
  const add = useCallback((draft: Draft) => {
    setDrafts((all) => [...all, draft]);
    return () => setDrafts((all) => all.filter((d) => d !== draft));
  }, []);
  const dirty = drafts.length > 0;
  const blocker = useBlocker(({ nextLocation }) => dirty && !stays(nextLocation));

  // Closing the tab and reloading: the browser asks in its own words.
  useEffect(() => {
    if (!dirty) return;
    const ask = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", ask);
    return () => window.removeEventListener("beforeunload", ask);
  }, [dirty]);

  return (
    <Drafts value={add}>
      {children}
      {dirty && <SaveBar drafts={drafts} />}
      <ConfirmModal open={blocker.state === "blocked"} onClose={() => blocker.reset?.()} onConfirm={() => blocker.proceed?.()} title="改动还没保存" cancelLabel="留下来" confirmLabel="不保存，离开" danger />
    </Drafts>
  );
}

function SaveBar({ drafts }: { drafts: Draft[] }) {
  const [saving, setSaving] = useState(false);
  const save = async () => {
    setSaving(true);
    for (const { actions } of drafts) await actions.current.save();
    setSaving(false);
  };

  // The toasts keep clear of the bar by its height.
  const bar = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const root = document.documentElement.style;
    const watch = new ResizeObserver(() => root.setProperty("--save-bar", `calc(${(bar.current?.offsetHeight ?? 0) + 8}px + env(safe-area-inset-bottom))`));
    watch.observe(bar.current!);
    return () => {
      watch.disconnect();
      root.setProperty("--save-bar", "0px");
    };
  }, []);

  return (
    <div
      ref={bar}
      role="region"
      aria-label="没保存的改动"
      className="animate-in sticky bottom-[calc(5rem+env(safe-area-inset-bottom)+var(--call-bar,0px))] z-30 space-y-1 rounded-lg border border-line bg-panel px-5 py-3 shadow-float lg:bottom-[calc(1.5rem+var(--call-bar,0px))]"
    >
      <div className="flex flex-wrap items-center justify-end gap-2">
        <p role="status" className="mr-auto text-sm font-medium">
          有改动没保存
        </p>
        <Button variant="ghost" disabled={saving} onClick={() => drafts.forEach(({ actions }) => actions.current.discard())}>
          不改了
        </Button>
        <Button variant="primary" loading={saving} onClick={save}>
          保存
        </Button>
      </div>
      {drafts.map(({ error }, i) => error && <Outcome key={i} result={{ ok: false, text: error }} />)}
    </div>
  );
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

// useEdits keeps what is changed in a form apart from what is saved, until the
// bar saves it. save may say what to tell instead of 已保存; what it throws
// stands in the bar until the next change. name goes in front of that where
// several forms share a page.
export function useEdits<T extends object>(saved: T, save: (edits: Partial<T>) => Promise<string | void>, { name, onDiscard }: { name?: string; onDiscard?: () => void } = {}) {
  const toast = useToast();
  const [edits, setEdits] = useState<Partial<T>>({});
  const [error, setError] = useState("");
  const dirty = (Object.keys(edits) as (keyof T)[]).some((key) => !same(edits[key], saved[key]));

  const actions = useRef<Actions>(null!);
  actions.current = {
    save: async () => {
      setError("");
      try {
        const said = await save(edits);
        // What was typed while it was being saved stays.
        setEdits((now) => {
          const left = { ...now };
          for (const key of Object.keys(edits) as (keyof T)[]) if (left[key] === edits[key]) delete left[key];
          return left;
        });
        toast.ok(said || "已保存");
      } catch (e) {
        setError((name ? `${name}：` : "") + (e as Error).message);
      }
    },
    discard: () => {
      setEdits({});
      setError("");
      onDiscard?.();
    },
  };
  const add = useContext(Drafts);
  useEffect(() => {
    if (dirty) return add({ error, actions });
  }, [add, dirty, error]);

  const edit = (change: Partial<T>) => {
    setEdits((now) => ({ ...now, ...change }));
    setError("");
  };
  return { form: { ...saved, ...edits } as T, edit, dirty, discard: () => actions.current.discard() };
}

// useAtOnce shows a changed switch or choice while it is being saved, and goes
// back with the reason when that fails.
export function useAtOnce<T extends object>(saved: T, save: (change: Partial<T>) => Promise<unknown>) {
  const toast = useToast();
  const [sending, setSending] = useState<Partial<T>[]>([]);
  const change = (patch: Partial<T>) => {
    setSending((all) => [...all, patch]);
    save(patch)
      .catch((e: Error) => toast.error(e.message))
      .finally(() => setSending((all) => all.filter((one) => one !== patch)));
  };
  return [Object.assign({}, saved, ...sending) as T, change] as const;
}
