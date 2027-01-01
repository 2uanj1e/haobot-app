import clsx from "clsx";
import { Fragment, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { useNavigate, useSearchParams } from "react-router-dom";
import { AlertCircle, ArrowLeft, Copy, Download, Inbox, Loader2, MoreHorizontal, Paperclip, Phone, RotateCw, ScrollText, Search, ShieldCheck, SquarePen, Trash2, UserPlus, X } from "lucide-react";
import { api, type ClassifierSettings, type Conversation, type Finding, type Message, type MMSPart, type Page, type Status } from "../lib/api";
import { useStatus } from "../lib/hooks";
import { bytes, dateTime, shortTime } from "../lib/format";
import { sourceLabel } from "../lib/categories";
import { knownDevices, sendState } from "../lib/devices";
import { isPersonalNumber, smsParts } from "../lib/sms";
import { usePrefs } from "../lib/prefs";
import { Badge, Button, Card, ConfirmModal, Count, Empty, IconButton, Input, Segmented, Spinner, Textarea, useToast } from "../components/ui";
import { CardDot, CardName } from "../components/DeviceIdentity";
import { CategoryMark, CodePill, SenderAvatar, preview } from "../components/MessageParts";
import { NewMessageModal } from "../components/NewMessage";
import { ContactModal } from "../components/ContactModal";
import { Popover } from "../components/Popover";
import { ClassificationModal } from "../components/ClassifyLog";

const PAGE = 30;

export function Messages() {
  const [params, setParams] = useSearchParams();
  const navigate = useNavigate();
  const { data: status } = useStatus();
  const q = params.get("q") ?? "";
  const category = params.get("category") ?? "";
  const since = params.get("since") ?? "";
  const unread = params.get("unread") === "1";
  const device = params.get("device") ?? "";
  const openDevice = params.get("d");
  const openPeer = params.get("peer");
  const [search, setSearch] = useState(q);
  const [composing, setComposing] = useState(false);
  const devices = knownDevices(status);
  const multi = devices.length > 1;

  const update = (patch: Record<string, string | null>) => {
    const next = new URLSearchParams(params);
    for (const [k, v] of Object.entries(patch)) {
      if (v) next.set(k, v);
      else next.delete(k);
    }
    setParams(next, { replace: true });
  };

  useEffect(() => {
    const t = setTimeout(() => search !== q && update({ q: search }), 300);
    return () => clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [search]);

  const list = useInfiniteQuery({
    queryKey: ["conversations", q, category, since, unread, device],
    queryFn: ({ pageParam }) => {
      const p = new URLSearchParams({ page: String(pageParam), pageSize: String(PAGE) });
      if (q) p.set("q", q);
      if (category) p.set("category", category);
      if (since) p.set("since", since);
      if (unread) p.set("unread", "1");
      if (device) p.set("device", device);
      return api.get<Page<Conversation>>(`/api/conversations?${p}`);
    },
    initialPageParam: 1,
    getNextPageParam: (last) => (last.page * last.pageSize < last.total ? last.page + 1 : undefined),
  });
  const items = useMemo(() => list.data?.pages.flatMap((p) => p.items) ?? [], [list.data]);
  const categories = Object.entries(status?.messages.categories ?? {}).sort((a, b) => b[1] - a[1]);
  const pending = status?.messages.pending ?? 0;
  const isOpen = openDevice !== null && openPeer !== null;

  const open = (c: { deviceId: string; peer: string }) => update({ d: c.deviceId, peer: c.peer });
  const close = () => update({ d: null, peer: null });

  return (
    <div className="space-y-5">
      <div className={clsx("flex flex-wrap items-center gap-x-4 gap-y-3", isOpen && "max-lg:hidden")}>
        <h1 className="mr-auto text-[28px] font-semibold tracking-tight">短信</h1>
        {multi && (
          <Segmented
            size="sm"
            className="max-sm:order-3"
            label="按 SIM 卡筛选"
            value={device}
            onChange={(id) => update({ device: id })}
            options={[
              { value: "", label: "全部" },
              ...devices.map((d) => ({
                value: d.id,
                label: (
                  <>
                    <CardDot id={d.id} size="sm" />
                    <span className="max-w-24 truncate">{d.name}</span>
                  </>
                ),
              })),
            ]}
          />
        )}
        <Button variant="primary" icon={SquarePen} className="max-sm:order-2" onClick={() => setComposing(true)} disabled={!devices.length}>
          新短信
        </Button>
      </div>

      <div className="grid gap-5 lg:grid-cols-[minmax(0,22rem)_minmax(0,1fr)]">
        <Card className={clsx("flex flex-col lg:h-[calc(100vh-8.25rem)]", isOpen && "max-lg:hidden")}>
          <div className="border-b border-line p-3 pb-2">
            <div className="relative">
              <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-subtle" />
              <Input value={search} onChange={(e) => setSearch(e.target.value)} placeholder="搜索" aria-label="搜索号码或内容" className="pl-9" />
              {search && <IconButton icon={X} label="清除搜索" onClick={() => setSearch("")} className="absolute top-0.5 right-0.5" />}
            </div>
            <div className="scroll-thin -mx-1 mt-2 flex overflow-x-auto px-1">
              <FilterChip active={!category && !unread && !since} onClick={() => update({ category: null, unread: null, since: null })}>
                全部
              </FilterChip>
              <FilterChip active={unread} onClick={() => update({ unread: unread ? null : "1" })}>
                未读
              </FilterChip>
              {(category.includes(",") || since) && (
                <FilterChip active onClick={() => update({ category: null, since: null })}>
                  {[since === "today" && "今天的", category && category.split(",").join("、")].filter(Boolean).join("")}
                  <X className="size-3.5" />
                </FilterChip>
              )}
              {categories.map(([name]) => (
                <FilterChip key={name} active={category === name} onClick={() => update({ category: category === name ? null : name, since: null })}>
                  {name}
                </FilterChip>
              ))}
              {pending > 0 && (
                <FilterChip active={category === "-"} onClick={() => update({ category: category === "-" ? null : "-" })}>
                  待分类
                </FilterChip>
              )}
            </div>
          </div>
          <div className="scroll-thin min-h-0 flex-1 overflow-y-auto">
            {list.isPending ? (
              <div className="flex h-40 items-center justify-center">
                <Spinner />
              </div>
            ) : items.length === 0 ? (
              <Empty icon={Inbox} title={q || category || since || unread || device ? "没有找到" : "还没有短信"} />
            ) : (
              <div>
                {items.map((c) => (
                  <ConversationRow key={c.deviceId + "|" + c.peer} c={c} active={c.deviceId === openDevice && c.peer === openPeer} onClick={() => open(c)} />
                ))}
                {list.hasNextPage && (
                  <div className="py-3 text-center">
                    <Button size="sm" variant="ghost" loading={list.isFetchingNextPage} onClick={() => list.fetchNextPage()}>
                      加载更多
                    </Button>
                  </div>
                )}
              </div>
            )}
          </div>
        </Card>

        <div className={clsx(!isOpen && "hidden lg:block")}>
          {isOpen && <Thread key={openDevice + "|" + openPeer} deviceId={openDevice!} peer={openPeer!} status={status} onBack={close} />}
        </div>
      </div>

      {composing && (
        <NewMessageModal
          status={status}
          defaultDevice={device || openDevice || ""}
          onClose={() => setComposing(false)}
          onSent={(m) => {
            setComposing(false);
            navigate(`/messages?d=${encodeURIComponent(m.deviceId)}&peer=${encodeURIComponent(m.peer)}`);
          }}
        />
      )}
    </div>
  );
}

function FilterChip({ active, onClick, children }: { active: boolean; onClick: () => void; children: ReactNode }) {
  return (
    <button
      type="button"
      aria-pressed={active}
      onClick={onClick}
      className={clsx("inline-flex h-7 shrink-0 items-center gap-1 rounded px-2.5 text-[13px] whitespace-nowrap transition", active ? "bg-accent/10 font-medium text-accent" : "text-muted hover:text-fg")}
    >
      {children}
    </button>
  );
}

function ConversationRow({ c, active, onClick }: { c: Conversation; active: boolean; onClick: () => void }) {
  const last = c.last;
  const outgoing = last.direction === "out";
  return (
    <div className={clsx("group relative flex gap-3 pl-3", active ? "bg-accent/10" : "hover:bg-panel-2")}>
      {/* Covers the row; the code to copy sits on top of it. */}
      <button type="button" aria-label={[displayPeer(c), c.unread > 0 && `${c.unread} 条未读`, (outgoing ? "我：" : "") + preview(last), shortTime(c.lastAt)].filter(Boolean).join("，")} aria-current={active ? "true" : undefined} onClick={onClick} className="absolute inset-0 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent" />
      <span className="pt-3">
        <SenderAvatar message={{ ...last, category: outgoing ? "个人消息" : last.category, avatar: c.avatar }} />
      </span>
      <div className="min-w-0 flex-1 border-b border-line py-2.5 pr-3 group-last:border-b-0">
        <div className="flex items-center gap-2">
          <span className={clsx("truncate text-[15px]", c.unread ? "font-semibold" : "font-medium")}>{displayPeer(c)}</span>
          <span className="ml-auto shrink-0 text-xs text-subtle tabular-nums">{shortTime(c.lastAt)}</span>
        </div>
        <div className="flex items-start gap-2">
          <p className="line-clamp-2 flex-1 text-sm leading-snug text-muted">
            {outgoing && last.status === "failed" && <AlertCircle className="mr-1 -mt-0.5 inline size-3.5 text-bad" />}
            {outgoing && "我："}
            {preview(last)}
          </p>
          {c.unread > 0 && <Count n={c.unread} className="mt-0.5" />}
        </div>
        <div className="mt-1 flex flex-wrap items-center gap-2 empty:hidden">
          <CardName id={c.deviceId} />
          {!outgoing && <CategoryMark name={last.category} />}
          {!outgoing && last.code && (
            <span className="relative">
              <CodePill code={last.code} />
            </span>
          )}
        </div>
      </div>
    </div>
  );
}

function displayPeer(c: Conversation): string {
  return c.name || (c.last.direction === "in" ? c.last.sender || c.peer : c.peer);
}

// ---------------- Thread ----------------

function Thread({ deviceId, peer, status, onBack }: { deviceId: string; peer: string; status?: Status; onBack: () => void }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const toast = useToast();
  const [confirmDelete, setConfirmDelete] = useState(false);
  const scroller = useRef<HTMLDivElement>(null);
  const stick = useRef(true);

  const thread = useInfiniteQuery({
    queryKey: ["thread", deviceId, peer],
    queryFn: ({ pageParam }) => api.get<Page<Message>>(`/api/conversations/messages?device=${encodeURIComponent(deviceId)}&peer=${encodeURIComponent(peer)}&page=${pageParam}&pageSize=${PAGE}`),
    initialPageParam: 1,
    getNextPageParam: (last) => (last.page * last.pageSize < last.total ? last.page + 1 : undefined),
  });
  // Pages arrive newest first; show oldest at the top.
  const messages = useMemo(() => (thread.data?.pages.flatMap((p) => p.items) ?? []).slice().reverse(), [thread.data]);
  const unread = messages.some((m) => m.direction === "in" && !m.read);
  const newestId = messages[messages.length - 1]?.id;
  const lastIncoming = [...messages].reverse().find((m) => m.direction === "in");

  useEffect(() => {
    if (!unread) return;
    api.post("/api/conversations/read", { deviceId, peer }).then(() => {
      qc.invalidateQueries({ queryKey: ["thread", deviceId, peer] });
      qc.invalidateQueries({ queryKey: ["conversations"] });
      qc.invalidateQueries({ queryKey: ["status"] });
    });
  }, [unread, deviceId, peer, qc]);

  // Keep the view pinned to the newest message unless the user scrolled up.
  useLayoutEffect(() => {
    const el = scroller.current;
    if (el && stick.current) el.scrollTop = el.scrollHeight;
  }, [newestId, messages.length]);

  const removeConversation = async () => {
    try {
      await api.post("/api/conversations/delete", { deviceId, peer });
      toast.ok("会话已删除");
      qc.invalidateQueries({ queryKey: ["conversations"] });
      qc.invalidateQueries({ queryKey: ["status"] });
      onBack();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setConfirmDelete(false);
    }
  };

  const number = lastIncoming?.sender || peer;
  const named = messages[0];
  const [adding, setAdding] = useState(false);

  return (
    <Card className="flex h-[calc(100dvh-10.5rem)] min-h-[480px] flex-col lg:h-[calc(100vh-8.25rem)]">
      <div className="flex items-center gap-3 border-b border-line px-4 py-3">
        <IconButton icon={ArrowLeft} label="返回会话列表" onClick={onBack} className="lg:hidden" />
        <div className="min-w-0 flex-1">
          <h2 className="truncate text-[17px] font-semibold tracking-tight">{named?.name || number}</h2>
          <p className="flex items-center gap-2 text-[13px] text-muted tabular-nums">
            {named?.name && <span className="truncate">{number}</span>}
            <CardName id={deviceId} />
          </p>
        </div>
        {isPersonalNumber(peer) && <IconButton icon={Phone} label="拨打电话" onClick={() => navigate(`/calls?to=${encodeURIComponent(peer)}&d=${encodeURIComponent(deviceId)}`)} />}
        {named && named.nameSource !== "contact" && <IconButton icon={UserPlus} label="加入通讯录" onClick={() => setAdding(true)} />}
        <IconButton icon={Trash2} label="删除会话" onClick={() => setConfirmDelete(true)} className="hover:text-bad" />
      </div>
      {adding && <ContactModal initial={{ name: named?.name ?? "", number, note: "" }} onClose={() => setAdding(false)} />}

      <div
        ref={scroller}
        onScroll={(e) => {
          const el = e.currentTarget;
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
        }}
        className="scroll-thin min-h-0 flex-1 space-y-1.5 overflow-y-auto px-4 py-4"
      >
        {thread.hasNextPage && (
          <div className="pb-2 text-center">
            <Button
              size="sm"
              variant="ghost"
              loading={thread.isFetchingNextPage}
              onClick={() => {
                stick.current = false;
                thread.fetchNextPage();
              }}
            >
              加载更早的消息
            </Button>
          </div>
        )}
        {thread.isPending ? (
          <div className="flex h-full items-center justify-center">
            <Spinner />
          </div>
        ) : messages.length === 0 ? (
          <Empty icon={Inbox} title="会话为空" />
        ) : (
          messages.map((m, i) => (
            <Fragment key={m.id}>
              {(i === 0 || !sameDay(messages[i - 1].sentAt, m.sentAt)) && <DayDivider at={m.sentAt} />}
              <Bubble m={m} />
            </Fragment>
          ))
        )}
      </div>

      <Composer
        deviceId={deviceId}
        peer={peer}
        status={status}
        onSent={() => {
          stick.current = true;
        }}
      />

      <ConfirmModal open={confirmDelete} onClose={() => setConfirmDelete(false)} onConfirm={removeConversation} danger title="删除整个会话？" description="与这个号码在这台设备上的全部往来短信都会被删除，无法恢复。" confirmLabel="删除" />
    </Card>
  );
}

function sameDay(a: string, b: string) {
  return new Date(a).toDateString() === new Date(b).toDateString();
}

function DayDivider({ at }: { at: string }) {
  const d = new Date(at);
  const today = new Date();
  const yesterday = new Date(Date.now() - 86400000);
  const label =
    d.toDateString() === today.toDateString()
      ? "今天"
      : d.toDateString() === yesterday.toDateString()
        ? "昨天"
        : d.getFullYear() === today.getFullYear()
          ? `${d.getMonth() + 1}月${d.getDate()}日`
          : `${d.getFullYear()}年${d.getMonth() + 1}月${d.getDate()}日`;
  return (
    <p className="pt-4 pb-1 text-center text-xs text-subtle first:pt-0">{label}</p>
  );
}

function Bubble({ m }: { m: Message }) {
  const out = m.direction === "out";
  const [menu, setMenu] = useState(false);
  const time = new Date(m.sentAt).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit" });
  return (
    <div className={clsx("group flex items-end gap-2", out ? "justify-end" : "justify-start")}>
      {out && <BubbleMenu m={m} open={menu} setOpen={setMenu} align="right" />}
      <div className={clsx("max-w-[85%] sm:max-w-[75%]", out && "items-end")}>
        <div
          className={clsx(
            "rounded-lg px-3.5 py-2 text-[15px] leading-relaxed break-words whitespace-pre-wrap select-text",
            out ? "bg-accent-fill text-white" : "bg-line",
            out && m.status === "failed" && "opacity-70",
          )}
        >
          {m.binary ? <span className="font-mono text-xs">{m.body}</span> : m.kind === "mms" ? <MMSBody m={m} /> : m.body || <span className="text-subtle">（无内容）</span>}
        </div>
        <div className={clsx("mt-1 flex flex-wrap items-center gap-2 px-1 text-xs text-subtle", out && "justify-end")}>
          {!out && <CategoryMark name={m.category} />}
          {!out && m.code && <CodePill code={m.code} />}
          {!m.complete && <span className="text-warn">分段不完整</span>}
          <span title={dateTime(m.sentAt)}>{time}</span>
          {out && <SendStatus m={m} />}
        </div>
      </div>
      {!out && <BubbleMenu m={m} open={menu} setOpen={setMenu} align="left" />}
    </div>
  );
}

function MMSBody({ m }: { m: Message }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [starting, setStarting] = useState(false);
  const downloading = m.mmsState === "downloading" || starting;
  const expired = !!m.mmsExpiry && new Date(m.mmsExpiry).getTime() < Date.now();
  const download = async () => {
    setStarting(true);
    try {
      await api.post(`/api/messages/${m.id}/mms/download`);
      qc.invalidateQueries({ queryKey: ["thread"] });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setStarting(false);
    }
  };
  if (m.mmsState === "downloaded") {
    // SMIL only lays out the slides; its text and pictures are parts of their own.
    const parts = (m.mmsParts ?? []).filter((p) => p.contentType !== "application/smil");
    return (
      <div className="space-y-2">
        {m.body && <p className="font-medium">{m.body}</p>}
        {parts.length === 0 && <p className="text-subtle">（彩信里没有内容）</p>}
        {parts.map((p) => (
          <MMSPartView key={p.id} part={p} />
        ))}
      </div>
    );
  }
  return (
    <div>
      <p className="font-medium">彩信{m.body && `：${m.body}`}</p>
      <p className="mt-1 text-xs text-muted">
        {m.mmsSize ? bytes(m.mmsSize) : ""}
        {m.mmsExpiry ? `${m.mmsSize ? " · " : ""}${expired ? "已于" : "有效期至"} ${dateTime(m.mmsExpiry)}${expired ? " 过期" : ""}` : ""}
      </p>
      {m.mmsState === "failed" && (
        <p className="mt-1 flex items-start gap-1 text-xs text-bad">
          <AlertCircle className="mt-0.5 size-3 shrink-0" />
          下载失败：{m.mmsError || "未知原因"}
        </p>
      )}
      {m.mmsUrl ? (
        <div className="mt-2 flex flex-wrap items-center gap-2">
          <Button size="sm" icon={Download} loading={downloading} onClick={download}>
            {downloading ? "正在下载" : m.mmsState === "failed" ? "重新下载" : "下载彩信"}
          </Button>
          <span className="text-xs text-subtle">{downloading ? "要十几秒到一分钟" : "会用一点流量"}</span>
        </div>
      ) : (
        <p className="mt-1 text-xs text-subtle">这条通知没有下载地址</p>
      )}
    </div>
  );
}

function MMSPartView({ part }: { part: MMSPart }) {
  if (part.contentType === "text/plain") return part.text ? <p>{part.text}</p> : null;
  if (part.contentType.startsWith("image/") && part.contentType !== "image/vnd.wap.wbmp")
    return (
      <a href={part.url} target="_blank" rel="noopener noreferrer" className="block">
        <img src={part.url} alt={part.name || "彩信图片"} loading="lazy" className="max-h-80 max-w-full rounded-md bg-white object-contain ring-1 ring-line" />
      </a>
    );
  return (
    <a href={part.url} download className="inline-flex items-center gap-1.5 rounded-md bg-panel px-2.5 py-1.5 text-xs text-fg hover:underline">
      <Paperclip className="size-3.5" />
      {part.name || part.contentType}
      <span className="text-subtle">{bytes(part.size)}</span>
    </a>
  );
}

function SendStatus({ m }: { m: Message }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  if (m.status === "sending")
    return (
      <span className="flex items-center gap-1">
        <Loader2 className="size-3 animate-spin" />
        发送中
      </span>
    );
  if (m.status !== "failed") return null;
  return (
    <span className="flex items-center gap-1.5 text-bad" title={m.error}>
      <AlertCircle className="size-3" />
      发送失败{m.error ? `：${m.error}` : ""}
      <button
        type="button"
        disabled={busy}
        className="inline-flex items-center gap-0.5 font-medium text-accent hover:underline"
        onClick={async () => {
          setBusy(true);
          try {
            await api.post(`/api/messages/${m.id}/resend`);
            qc.invalidateQueries({ queryKey: ["thread"] });
          } catch (e) {
            toast.error((e as Error).message);
          } finally {
            setBusy(false);
          }
        }}
      >
        <RotateCw className={clsx("size-3", busy && "animate-spin")} />
        重发
      </button>
    </span>
  );
}

function BubbleMenu({ m, open, setOpen, align }: { m: Message; open: boolean; setOpen: (v: boolean) => void; align: "left" | "right" }) {
  const { pro } = usePrefs();
  const qc = useQueryClient();
  const toast = useToast();
  const anchor = useRef<HTMLButtonElement>(null);
  const [confirm, setConfirm] = useState(false);
  const [redacted, setRedacted] = useState(false);
  const [why, setWhy] = useState(false);
  const { data: classifier } = useQuery({ queryKey: ["classifier"], queryFn: () => api.get<ClassifierSettings>("/api/settings/classifier"), enabled: open });
  const refresh = () => {
    qc.invalidateQueries({ queryKey: ["thread"] });
    qc.invalidateQueries({ queryKey: ["conversations"] });
    qc.invalidateQueries({ queryKey: ["status"] });
  };
  const close = () => {
    setOpen(false);
    setRedacted(false);
  };
  return (
    <div className="mb-6 shrink-0">
      <IconButton ref={anchor} icon={MoreHorizontal} label="更多操作" onClick={() => setOpen(!open)} className={clsx("size-7 opacity-0 transition group-hover:opacity-100 focus:opacity-100", open && "opacity-100")} />
      <Popover anchor={anchor} open={open} onClose={close} width={260} align={align === "right" ? "end" : "start"}>
        <div className="space-y-1">
          {!m.binary && (
            <MenuItem
              icon={Copy}
              onClick={async () => {
                try {
                  await navigator.clipboard.writeText(m.body);
                  toast.ok("已复制");
                } catch {
                  toast.error("复制失败");
                }
                close();
              }}
            >
              复制内容
            </MenuItem>
          )}
          {m.direction === "in" && (
            <>
              <div className="px-2 py-1.5">
                <p className="mb-1 px-1 text-xs text-muted">分类{m.category && pro && `（${sourceLabel[m.categorySource] ?? ""}判定）`}</p>
                <div className="grid grid-cols-2 gap-0.5">
                  {(classifier?.categories ?? []).map((c) => (
                    <button
                      key={c.name}
                      type="button"
                      aria-pressed={c.name === m.category}
                      onClick={async () => {
                        close();
                        if (c.name === m.category) return;
                        try {
                          await api.patch(`/api/messages/${m.id}`, { category: c.name });
                          toast.ok(`已改为“${c.name}”`);
                          refresh();
                        } catch (err) {
                          toast.error((err as Error).message);
                        }
                      }}
                      className={clsx("truncate rounded px-2 py-1 text-left text-[13px]", c.name === m.category ? "bg-accent/10 font-medium text-accent" : "hover:bg-panel-2")}
                    >
                      {c.name}
                    </button>
                  ))}
                </div>
              </div>
              <MenuItem
                icon={ScrollText}
                onClick={() => {
                  setWhy(true);
                  close();
                }}
              >
                为什么这样分
              </MenuItem>
            </>
          )}
          {pro && m.direction === "in" && (
            <MenuItem icon={ShieldCheck} onClick={() => setRedacted(!redacted)}>
              {redacted ? "隐藏脱敏预览" : "脱敏预览"}
            </MenuItem>
          )}
          {redacted && <RedactedPreview id={m.id} />}
          {pro && <p className="px-2 text-xs text-subtle">编号 {m.id} · 入库 {dateTime(m.receivedAt)} · {m.parts} 段</p>}
          <MenuItem
            icon={Trash2}
            danger
            onClick={() => {
              setConfirm(true);
              close();
            }}
          >
            删除这条
          </MenuItem>
        </div>
      </Popover>
      {why && <ClassificationModal messageId={m.id} onClose={() => setWhy(false)} />}
      <ConfirmModal
        open={confirm}
        onClose={() => setConfirm(false)}
        danger
        title="删除这条短信？"
        description="删除后无法恢复。"
        confirmLabel="删除"
        onConfirm={async () => {
          try {
            await api.del(`/api/messages/${m.id}`);
            refresh();
          } catch (e) {
            toast.error((e as Error).message);
          }
          setConfirm(false);
        }}
      />
    </div>
  );
}

function MenuItem({ icon: Icon, onClick, children, danger }: { icon: typeof Copy; onClick: () => void; children: ReactNode; danger?: boolean }) {
  return (
    <button type="button" onClick={onClick} className={clsx("flex w-full items-center gap-2.5 rounded-md px-3 py-2 text-left text-sm hover:bg-panel-2", danger ? "text-bad" : "text-fg")}>
      <Icon className="size-4" />
      {children}
    </button>
  );
}

function RedactedPreview({ id }: { id: number }) {
  const { data, isPending } = useQuery({
    queryKey: ["message", id, "redacted"],
    queryFn: () => api.get<{ sender: string; text: string; findings: Finding[] }>(`/api/messages/${id}/redacted`),
  });
  if (isPending) return <Spinner className="mx-2" />;
  if (!data) return null;
  return (
    <div className="space-y-1.5 px-2">
      <div className="flex flex-wrap gap-1">{data.findings.length === 0 ? <span className="text-xs text-muted">没有敏感信息</span> : data.findings.map((f) => <Badge key={f.kind} tone="warn">{`${f.kind} ×${f.count}`}</Badge>)}</div>
      <pre className="max-h-40 overflow-y-auto rounded-md bg-panel-2 p-2 font-mono text-[11px] whitespace-pre-wrap">{data.text}</pre>
    </div>
  );
}

// ---------------- Composer ----------------

function Composer({ deviceId, peer, status, onSent }: { deviceId: string; peer: string; status?: Status; onSent: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const device = status?.devices.find((d) => d.id === deviceId);
  const can = sendState(device);
  const est = smsParts(text);
  const tooLong = est.parts > 10;

  const send = async () => {
    if (!text.trim() || !can.ok || tooLong) return;
    setBusy(true);
    try {
      await api.post<Message>("/api/messages/send", { deviceId, to: peer, text });
      setText("");
      onSent();
      qc.invalidateQueries({ queryKey: ["thread", deviceId, peer] });
      qc.invalidateQueries({ queryKey: ["conversations"] });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="border-t border-line p-3">
      {!isPersonalNumber(peer) && (
        <p className="mb-2 flex items-center gap-1.5 text-xs text-warn">
          <AlertCircle className="size-3.5 shrink-0" />
          这像是服务号码，回复可能收不到，也可能另外收费
        </p>
      )}
      <div className="flex items-end gap-2">
        <Textarea
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
              e.preventDefault();
              send();
            }
          }}
          disabled={!can.ok}
          rows={2}
          aria-label="回复"
          placeholder={can.ok ? "⌘/Ctrl + Enter 发送" : `发不了：${can.reason}`}
          className="max-h-40 min-h-11 flex-1 resize-none"
        />
        <Button variant="primary" loading={busy} disabled={!can.ok || !text.trim() || tooLong} onClick={send} className="h-11">
          发送
        </Button>
      </div>
      {est.parts > 1 && <p className={clsx("mt-1.5 text-xs", tooLong ? "text-bad" : "text-muted")}>{tooLong ? `太长了，最多分 10 条，现在是 ${est.parts} 条` : `会分成 ${est.parts} 条发，按 ${est.parts} 条计费`}</p>}
    </div>
  );
}

