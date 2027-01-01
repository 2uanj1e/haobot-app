import clsx from "clsx";
import { Fragment, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { keepPreviousData, useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { AlertCircle, ArrowLeft, Copy, Download, Inbox, Loader2, MoreHorizontal, Paperclip, Phone, RotateCw, ScrollText, Search, ShieldCheck, SquarePen, Trash2, UserPlus, X } from "lucide-react";
import { api, type Conversation, type Finding, type Message, type MMSPart, type Page, type Status } from "../lib/api";
import { useStatus } from "../lib/hooks";
import { copyFailed, copyText } from "../lib/copyText";
import { bytes, dateTime, phoneNumber, shortTime } from "../lib/format";
import { sourceLabel, spamCategories } from "../lib/categories";
import { knownDevices, sendState } from "../lib/devices";
import { peerKey, smsParts, splitLinks } from "../lib/sms";
import { usePrefs } from "../lib/prefs";
import { classifierQuery, contactsQuery } from "../lib/queries";
import { useSearchText } from "../lib/useSearchText";
import { Badge, Button, Card, ConfirmModal, Count, Empty, IconButton, Input, LoadError, Segmented, Spinner, Textarea, useToast } from "../components/ui";
import { CardDot, CardName } from "../components/DeviceIdentity";
import { CategoryMark, CodePill, SenderAvatar, displayPeer, mmsText, preview } from "../components/MessageParts";
import { CannotSend, NewMessageModal, SendNotes } from "../components/NewMessage";
import { ContactModal } from "../components/ContactModal";
import { MoreMenu, Popover } from "../components/Popover";
import { ClassificationModal } from "../components/ClassifyLog";

const PAGE = 30;

export function Messages() {
  const [params, setParams] = useSearchParams();
  const navigate = useNavigate();
  // state.list is the list's address, when the list is one step back.
  const state = useLocation().state as { list: string } | null;
  const { data: status } = useStatus();
  const q = params.get("q") ?? "";
  const category = params.get("category") ?? "";
  const since = params.get("since") ?? "";
  const unread = params.get("unread") === "1";
  const device = params.get("device") ?? "";
  const openDevice = params.get("d");
  const openPeer = params.get("peer");
  const [composing, setComposing] = useState(false);
  const devices = knownDevices(status);
  const multi = devices.length > 1;
  const isOpen = openDevice !== null && openPeer !== null;
  // Reading a conversation takes it off the unread ones; kept stays among them
  // while it is open.
  const [kept, setKept] = useState<Conversation | null>(null);

  const update = (patch: Record<string, string | null>) => {
    const next = new URLSearchParams(params);
    for (const [k, v] of Object.entries(patch)) {
      if (v) next.set(k, v);
      else next.delete(k);
    }
    setKept(null);
    setParams(next, { replace: true, state });
  };
  const [search, setSearch] = useSearchText(q, (text) => update({ q: text }));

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
    placeholderData: keepPreviousData,
  });
  const shown = unread && kept?.deviceId === openDevice && kept?.peer === openPeer ? kept : null;
  const items = useMemo(() => {
    const found = list.data?.pages.flatMap((p) => p.items) ?? [];
    if (!shown || found.some((c) => c.deviceId === shown.deviceId && c.peer === shown.peer)) return found;
    const older = found.findIndex((c) => Date.parse(c.lastAt) < Date.parse(shown.lastAt));
    const at = older < 0 ? found.length : older;
    return [...found.slice(0, at), { ...shown, unread: 0 }, ...found.slice(at)];
  }, [list.data, shown]);
  const categories = Object.entries(status?.messages.categories ?? {}).sort((a, b) => b[1] - a[1]);
  const pending = status?.messages.pending ?? 0;
  const nothing = q ? "没有找到" : unread ? "没有未读短信" : category ? "没有这类短信" : since ? "今天还没有短信" : device ? "这张卡还没有短信" : "还没有短信";

  const alone = new URLSearchParams(params);
  alone.delete("d");
  alone.delete("peer");
  const listAddress = alone.toString();

  // Opened from the list, a conversation is a step of its own, so that going
  // back leads to the list; the next one takes its place.
  const listTop = useRef<number | null>(null);
  const show = (c: { deviceId: string; peer: string }, address: string) => {
    if (!isOpen) listTop.current = window.scrollY;
    const next = new URLSearchParams(address);
    next.set("d", c.deviceId);
    next.set("peer", c.peer);
    setParams(next, isOpen ? { replace: true, state } : { state: { list: address } });
  };
  const open = (c: Conversation) => {
    setKept(unread ? c : null);
    show(c, listAddress);
  };
  // With other filters by now, that step back would undo them.
  const close = () => (state?.list === listAddress ? navigate(-1) : update({ d: null, peer: null }));

  // On a phone the list was not on screen meanwhile, and the page was shorter.
  useLayoutEffect(() => {
    if (isOpen || listTop.current === null) return;
    window.scrollTo(0, listTop.current);
    listTop.current = null;
  }, [isOpen]);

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
              { value: "", label: "所有的卡" },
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
        <Button variant={isOpen ? "secondary" : "primary"} icon={SquarePen} className="max-sm:order-2" onClick={() => setComposing(true)} disabled={!devices.length}>
          新短信
        </Button>
      </div>

      <div className="grid gap-5 lg:grid-cols-[minmax(0,22rem)_minmax(0,1fr)]">
        <Card className={clsx("flex flex-col lg:h-[calc(100vh-8.25rem-var(--call-bar,0px))]", isOpen && "max-lg:hidden")}>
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
            {/* An empty list of the filter before says nothing about this one. */}
            {list.isPending || (list.isPlaceholderData && !items.length) ? (
              <div className="flex h-40 items-center justify-center">
                <Spinner />
              </div>
            ) : list.isError && !list.data ? (
              <LoadError query={list} />
            ) : items.length === 0 ? (
              <Empty icon={Inbox} title={nothing} />
            ) : (
              // Dims only when the answer to a new filter is slow to come.
              <div className={clsx("transition-opacity", list.isPlaceholderData && "opacity-50 delay-300")}>
                {items.map((c) => (
                  <ConversationRow key={c.deviceId + "|" + c.peer} c={c} showCard={!device} active={c.deviceId === openDevice && c.peer === openPeer} onClick={() => open(c)} />
                ))}
                {list.hasNextPage && (
                  <div className="py-3 text-center">
                    <Button size="sm" variant="ghost" loading={list.isFetchingNextPage} disabled={list.isPlaceholderData} onClick={() => list.fetchNextPage()}>
                      加载更多
                    </Button>
                  </div>
                )}
              </div>
            )}
          </div>
        </Card>

        <div className={clsx("min-w-0", !isOpen && "hidden lg:block")}>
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
            setKept(null);
            show(m, "");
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

function ConversationRow({ c, showCard, active, onClick }: { c: Conversation; showCard: boolean; active: boolean; onClick: () => void }) {
  const last = c.last;
  const outgoing = last.direction === "out";
  return (
    <div className={clsx("group relative flex gap-3 pl-3", active ? "bg-accent/10" : "hover:bg-panel-2")}>
      {/* Covers the row; the code to copy sits on top of it. */}
      <button type="button" aria-label={[displayPeer(c), c.unread > 0 && `${c.unread} 条未读`, (outgoing ? "你：" : "") + preview(last), shortTime(c.lastAt)].filter(Boolean).join("，")} aria-current={active ? "true" : undefined} onClick={onClick} className="absolute inset-0 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent" />
      <span className="pt-3">
        <SenderAvatar c={c} />
      </span>
      <div className="min-w-0 flex-1 border-b border-line py-2.5 pr-3 group-last:border-b-0">
        <div className="flex items-center gap-2">
          <span className={clsx("truncate text-[15px]", c.unread ? "font-semibold" : "font-medium")}>{displayPeer(c)}</span>
          <span className="ml-auto flex shrink-0 items-center gap-2">
            {showCard && <CardName id={c.deviceId} short className="max-w-24" />}
            <span className="text-xs text-subtle tabular-nums">{shortTime(c.lastAt)}</span>
          </span>
        </div>
        <div className="flex items-start gap-2">
          <p className="line-clamp-2 flex-1 text-sm leading-snug text-muted">
            {outgoing && last.status === "failed" && <AlertCircle className="mr-1 -mt-0.5 inline size-3.5 text-bad" />}
            {outgoing && "你："}
            {preview(last)}
          </p>
          {c.unread > 0 && <Count n={c.unread} />}
        </div>
        <div className="mt-1 flex flex-wrap items-center gap-2 empty:hidden">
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

// ---------------- Thread ----------------

function Thread({ deviceId, peer, status, onBack }: { deviceId: string; peer: string; status?: Status; onBack: () => void }) {
  const qc = useQueryClient();
  const navigate = useNavigate();
  const toast = useToast();
  const [confirmDelete, setConfirmDelete] = useState(false);
  const scroller = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  // Where the view is, counted from the end, while earlier messages load.
  const older = useRef<{ count: number; fromEnd: number } | null>(null);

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

  // Keep the view pinned to the newest message unless the user scrolled up, and
  // on what was read when earlier messages come in above.
  const pin = () => {
    const el = scroller.current;
    if (el && stick.current) el.scrollTop = el.scrollHeight;
  };
  useLayoutEffect(() => {
    const el = scroller.current;
    if (el && older.current && messages.length > older.current.count) {
      el.scrollTop = el.scrollHeight - older.current.fromEnd;
      older.current = null;
    } else pin();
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
  // Before the first message only the contacts can tell who this is.
  const { data: book } = useQuery({ ...contactsQuery, enabled: thread.isSuccess && !named });
  const name = named ? named.name : book?.items.find((c) => peerKey(c.number) === peer)?.name;
  const [adding, setAdding] = useState(false);
  const cards = knownDevices(status);
  const card = cards.length > 1 ? cards.find((d) => d.id === deviceId) : undefined;

  return (
    <Card className="flex h-[calc(100dvh-10.5rem-var(--call-bar,0px))] min-h-80 flex-col lg:h-[calc(100vh-8.25rem-var(--call-bar,0px))]">
      <div className="flex items-center gap-3 border-b border-line px-4 py-3">
        <IconButton icon={ArrowLeft} label="返回会话列表" onClick={onBack} className="-ml-3 lg:hidden" />
        <div className="min-w-0 flex-1">
          <h2 className="truncate text-[17px] font-semibold tracking-tight">{name || phoneNumber(number)}</h2>
          <p className="flex items-center gap-2 text-[13px] text-muted tabular-nums">
            {name && <span className="truncate">{phoneNumber(number)}</span>}
            <CardName id={deviceId} />
          </p>
        </div>
        <div className="-mr-3 flex items-center gap-1">
          {/* 106… only sends messages; 95555 or 10086 answers. */}
          {/^\+?(?!106)\d{3,15}$/.test(peer) && <IconButton icon={Phone} label="拨打电话" onClick={() => navigate(`/calls?to=${encodeURIComponent(peer)}&d=${encodeURIComponent(deviceId)}`)} />}
          {named && (
            <MoreMenu
              items={[
                ...(named.nameSource !== "contact" ? [{ icon: UserPlus, label: "加入通讯录", run: () => setAdding(true) }] : []),
                { icon: Trash2, label: "删除会话", danger: true, run: () => setConfirmDelete(true) },
              ]}
            />
          )}
        </div>
      </div>
      {adding && <ContactModal initial={{ name: named?.name ?? "", number, note: "" }} onClose={() => setAdding(false)} />}

      <div
        ref={scroller}
        onScroll={(e) => {
          const el = e.currentTarget;
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
          if (older.current) older.current.fromEnd = el.scrollHeight - el.scrollTop;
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
                const el = scroller.current!;
                stick.current = false;
                older.current = { count: messages.length, fromEnd: el.scrollHeight - el.scrollTop };
                thread.fetchNextPage();
              }}
            >
              更早的短信
            </Button>
          </div>
        )}
        {thread.isPending ? (
          <div className="flex h-full items-center justify-center">
            <Spinner />
          </div>
        ) : thread.isError && !thread.data ? (
          <LoadError query={thread} />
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
        onResize={pin}
      />

      <ConfirmModal
        open={confirmDelete}
        onClose={() => setConfirmDelete(false)}
        onConfirm={removeConversation}
        danger
        title={`删除和${name || phoneNumber(number)}的全部短信？`}
        description={`${card ? `只删${card.name}上的，` : ""}删除后找不回来`}
        confirmLabel="删除"
      />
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
    <div className="group">
      <div className={clsx("flex items-end gap-2", out ? "justify-end" : "justify-start")}>
        {out && <BubbleMenu m={m} open={menu} setOpen={setMenu} align="right" />}
        <div
          className={clsx(
            "max-w-[85%] min-w-0 rounded-lg px-3.5 py-2 text-[15px] leading-relaxed break-words whitespace-pre-wrap select-text sm:max-w-[75%]",
            out ? "bg-accent-fill text-white" : "bg-line",
            out && m.status === "failed" && "opacity-70",
          )}
        >
          {m.kind === "mms" && !m.binary ? <MMSBody m={m} /> : <SMSBody m={m} />}
        </div>
        {!out && <BubbleMenu m={m} open={menu} setOpen={setMenu} align="left" />}
      </div>
      <div className={clsx("mt-1 flex flex-wrap items-center gap-2 text-xs text-subtle", out && "justify-end")}>
        {!out && <CategoryMark name={m.category} />}
        {!out && m.code && <CodePill code={m.code} />}
        {!m.complete && <span className="text-warn">还有一段没收到</span>}
        <span title={dateTime(m.sentAt)}>{time}</span>
        {out && <SendStatus m={m} />}
      </div>
    </div>
  );
}

function SMSBody({ m }: { m: Message }) {
  const { pro } = usePrefs();
  if (m.binary) return pro ? <span className="font-mono text-xs">{m.body}</span> : <span className="text-subtle">这条内容显示不了</span>;
  if (!m.body) return <span className="text-subtle">（无内容）</span>;
  if (spamCategories.includes(m.category)) return m.body; // no links to where it wants people to go
  return splitLinks(m.body).map((part, i) =>
    part.url ? (
      <a key={i} href={part.text} target="_blank" rel="noopener noreferrer" className="underline underline-offset-2">
        {part.text}
      </a>
    ) : (
      part.text
    ),
  );
}

function MMSBody({ m }: { m: Message }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [starting, setStarting] = useState(false);
  const downloading = m.mmsState === "downloading" || starting;
  const expiry = m.mmsExpiry ? new Date(m.mmsExpiry) : null;
  const until = expiry && (expiry.getTime() < Date.now() ? "已过期，可能下载不到" : `${expiry.getMonth() + 1}月${expiry.getDate()}日前可下载`);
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
      <p className="mt-1 text-xs text-muted">{[m.mmsSize ? bytes(m.mmsSize) : "", until].filter(Boolean).join(" · ")}</p>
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
        <p className="mt-1 text-xs text-subtle">运营商没给下载地址，下不了</p>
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
    <span className="flex max-w-[85%] items-center gap-1.5 text-bad sm:max-w-[75%]" title={m.error}>
      <AlertCircle className="size-3 shrink-0" />
      发送失败{m.error ? `：${m.error}` : ""}
      <button
        type="button"
        disabled={busy}
        className="inline-flex shrink-0 items-center gap-0.5 font-medium whitespace-nowrap text-accent hover:underline"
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
  const { data: classifier } = useQuery({ ...classifierQuery, enabled: open });
  const refresh = () => {
    qc.invalidateQueries({ queryKey: ["thread"] });
    qc.invalidateQueries({ queryKey: ["conversations"] });
    qc.invalidateQueries({ queryKey: ["status"] });
  };
  const close = () => {
    setOpen(false);
    setRedacted(false);
  };
  const content = m.binary ? "" : m.kind === "mms" ? [m.body, mmsText(m)].filter(Boolean).join("\n") : m.body;
  return (
    <div className="mb-0.5 shrink-0">
      <IconButton ref={anchor} icon={MoreHorizontal} label="更多" onClick={() => setOpen(!open)} className={clsx("transition group-hover:opacity-100 focus:opacity-100", open ? "opacity-100" : "hoverable:opacity-0")} />
      <Popover anchor={anchor} open={open} onClose={close} width={260} align={align === "right" ? "end" : "start"}>
        <div className="space-y-1">
          {content && (
            <MenuItem
              icon={Copy}
              onClick={async () => {
                try {
                  await copyText(content);
                  toast.ok("已复制");
                } catch {
                  toast.error(copyFailed);
                }
                close();
              }}
            >
              复制内容
            </MenuItem>
          )}
          {m.direction === "in" && (
            <>
              <div className="px-1 py-1.5">
                <p className="mb-1 px-2 text-xs text-muted">分类{pro && m.category && m.categorySource && `（${sourceLabel[m.categorySource]}）`}</p>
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
              {(m.category || pro) && (
                <MenuItem
                  icon={ScrollText}
                  onClick={() => {
                    anchor.current?.focus(); // where the dialog puts the focus back
                    setWhy(true);
                    close();
                  }}
                >
                  为什么这样分
                </MenuItem>
              )}
            </>
          )}
          {pro && m.direction === "in" && (
            <MenuItem icon={ShieldCheck} onClick={() => setRedacted(!redacted)}>
              {redacted ? "隐藏脱敏预览" : "脱敏预览"}
            </MenuItem>
          )}
          {redacted && <RedactedPreview id={m.id} />}
          {pro && <p className="px-3 text-xs text-subtle">编号 {m.id} · 入库 {dateTime(m.receivedAt)} · {m.parts} 段</p>}
          <MenuItem
            icon={Trash2}
            danger
            onClick={() => {
              anchor.current?.focus();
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
        description="删除后找不回来"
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
  if (isPending) return <Spinner className="mx-3" />;
  if (!data) return null;
  return (
    <div className="space-y-1.5 px-3">
      <div className="flex flex-wrap gap-1">{data.findings.length === 0 ? <span className="text-xs text-muted">没有敏感信息</span> : data.findings.map((f) => <Badge key={f.kind} tone="warn">{`${f.kind} ×${f.count}`}</Badge>)}</div>
      <pre className="max-h-40 overflow-y-auto rounded-md bg-panel-2 p-2 font-mono text-[11px] whitespace-pre-wrap">{data.text}</pre>
    </div>
  );
}

// ---------------- Composer ----------------

const sendKeys = /^Mac/.test(navigator.platform) ? "⌘ + 回车" : "Ctrl + 回车";

function Composer({ deviceId, peer, status, onSent, onResize }: { deviceId: string; peer: string; status?: Status; onSent: () => void; onResize: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const device = status?.devices.find((d) => d.id === deviceId);
  const can = sendState(device);
  const blocked = !!status && !can.ok; // not while the status is still being read
  const tooLong = smsParts(text).parts > 10;

  // The box is one line high and grows with what is typed.
  const box = useRef<HTMLTextAreaElement>(null);
  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    el.style.height = "";
    el.style.height = `${el.scrollHeight}px`;
    onResize();
  }, [text]); // eslint-disable-line react-hooks/exhaustive-deps

  const send = async () => {
    if (busy || !text.trim() || !can.ok || tooLong) return;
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
    <div className="border-t border-line px-4 py-3">
      {blocked && <CannotSend device={device} reason={can.reason} />}
      {(!blocked || text) && (
        <div className={clsx("flex items-end gap-2", blocked && "mt-2")}>
          <Textarea
            value={text}
            onChange={(e) => {
              box.current = e.target;
              setText(e.target.value);
            }}
            onKeyDown={(e) => {
              if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
                e.preventDefault();
                send();
              }
            }}
            disabled={!can.ok}
            rows={1}
            aria-label="短信"
            placeholder="短信"
            className="max-h-40 min-h-11! flex-1 resize-none leading-6!"
          />
          <Button variant="primary" title={sendKeys} loading={busy} disabled={!can.ok || !text.trim() || tooLong} onClick={send} className="h-11">
            发送
          </Button>
        </div>
      )}
      <SendNotes to={peer} text={text} />
    </div>
  );
}
