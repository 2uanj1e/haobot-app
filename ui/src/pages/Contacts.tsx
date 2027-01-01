import clsx from "clsx";
import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { useNavigate, useSearchParams } from "react-router-dom";
import { BookUser, MessageSquare, Pencil, Phone, Plus, RotateCcw, Search, Trash2, UserPlus, X } from "lucide-react";
import { api, type Contact, type Conversation, type ImportResult, type Page, type YellowOrg, type YellowPages } from "../lib/api";
import { useStatus } from "../lib/hooks";
import { knownDevices, sendState } from "../lib/devices";
import { phoneNumber } from "../lib/format";
import { contactsQuery, yellowPagesQuery } from "../lib/queries";
import { peerKey } from "../lib/sms";
import { useSearchText } from "../lib/useSearchText";
import { Button, Card, ConfirmModal, Empty, IconButton, Input, LoadError, Modal, NameAvatar, Segmented, Spinner, Switch, useToast } from "../components/ui";
import { ContactModal, type ContactDraft } from "../components/ContactModal";
import { OrgModal } from "../components/OrgModal";
import { NewMessageModal } from "../components/NewMessage";
import { MoreMenu } from "../components/Popover";

type Tab = "mine" | "yellow";

// byName sorts by pinyin.
const byName = new Intl.Collator("zh-CN").compare;

export function Contacts() {
  const [params, setParams] = useSearchParams();
  const tab: Tab = params.get("tab") === "yellow" ? "yellow" : "mine";
  const update = (key: "tab" | "q", value: string) => {
    const next = new URLSearchParams(params);
    if (value) next.set(key, value);
    else next.delete(key);
    setParams(next, { replace: true });
  };
  const [q, setQ] = useSearchText(params.get("q") ?? "", (text) => update("q", text));
  const [editing, setEditing] = useState<ContactDraft | null>(null);
  const [editingOrg, setEditingOrg] = useState<YellowOrg | null>(null);
  const [importing, setImporting] = useState<string | null>(null);
  const picker = useRef<HTMLInputElement>(null);
  const yellow = useQuery(yellowPagesQuery);
  const categories = useMemo(() => [...new Set(yellow.data?.orgs.map((o) => o.category))].sort(byName), [yellow.data]);

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
        <h1 className="mr-auto text-[28px] font-semibold tracking-tight">通讯录</h1>
        <div className="flex">
          <Button variant="ghost" className="px-3!" onClick={() => picker.current?.click()}>
            导入
          </Button>
          {/* The server answers with a file to save, so the page stays. */}
          <Button variant="ghost" className="px-3!" onClick={() => (window.location.href = tab === "mine" ? "/api/contacts/export" : "/api/yellowpages/export")}>
            导出
          </Button>
        </div>
        <Button variant="primary" icon={Plus} onClick={() => (tab === "mine" ? setEditing({ name: "", number: "", note: "" }) : setEditingOrg({ name: "", category: "", numbers: [] }))}>
          {tab === "mine" ? "联系人" : "机构"}
        </Button>
      </div>
      <div className="flex flex-wrap items-center gap-3">
        <Segmented
          label="通讯录"
          value={tab}
          onChange={(t) => update("tab", t === "yellow" ? t : "")}
          options={[
            { value: "mine", label: "我的" },
            { value: "yellow", label: "黄页" },
          ]}
        />
        <div className="relative min-w-48 flex-1">
          <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-subtle" />
          <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder="搜索" aria-label={tab === "mine" ? "搜索名字、号码或备注" : "搜索机构、分类或号码"} className="h-9! pl-9" />
          {q && <IconButton icon={X} label="清除" onClick={() => setQ("")} className="absolute top-0 right-0" />}
        </div>
      </div>
      {tab === "mine" ? <MyContacts q={q} onEdit={setEditing} /> : <Yellow q={q} pages={yellow} onSave={setEditing} onEdit={setEditingOrg} />}
      {editing && <ContactModal initial={editing} onClose={() => setEditing(null)} />}
      {editingOrg && <OrgModal initial={editingOrg} categories={categories} onClose={() => setEditingOrg(null)} />}
      {importing !== null && (
        <ImportModal
          kind={tab}
          text={importing}
          onClose={() => setImporting(null)}
          onAgain={() => {
            setImporting(null);
            picker.current?.click();
          }}
        />
      )}
      <input
        ref={picker}
        type="file"
        accept={tab === "mine" ? ".vcf,text/vcard,text/x-vcard" : ".json,application/json"}
        hidden
        onChange={async (e) => {
          const file = e.target.files?.[0];
          e.target.value = "";
          if (file) setImporting(await file.text());
        }}
      />
    </div>
  );
}

// match compares loosely: case, spaces and dashes are ignored.
const fold = (s: string) => s.toLowerCase().replace(/[\s()-]/g, "");
const matches = (q: string, ...fields: string[]) => !q || fields.some((f) => fold(f).includes(fold(q)));

function useActions() {
  const navigate = useNavigate();
  const { data: status } = useStatus();
  const devices = knownDevices(status);
  const device = devices.find((d) => sendState(d).ok) ?? devices[0];
  return {
    status,
    devices,
    call: (n: string) => navigate(`/calls?to=${encodeURIComponent(n.replace(/[^\d+*#]/g, ""))}${device ? `&d=${encodeURIComponent(device.id)}` : ""}`),
    thread: (deviceId: string, peer: string) => navigate(`/messages?d=${encodeURIComponent(deviceId)}&peer=${encodeURIComponent(peer)}`),
  };
}

function MyContacts({ q, onEdit }: { q: string; onEdit: (c: ContactDraft) => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const { status, devices, call, thread } = useActions();
  const [confirm, setConfirm] = useState<Contact | null>(null);
  const [writing, setWriting] = useState<string | null>(null); // the number a new message goes to
  const [finding, setFinding] = useState<string | null>(null);
  const here = useRef(false);
  useEffect(() => {
    here.current = true;
    return () => {
      here.current = false;
    };
  }, []);
  const list = useQuery(contactsQuery);
  const items = (list.data?.items ?? []).filter((c) => matches(q, c.name, c.number, c.note)).sort((a, b) => byName(a.name, b.name));

  // Of several cards it takes the one last used with this number; if none was,
  // the user picks one.
  const message = async (number: string) => {
    if (finding) return;
    const peer = peerKey(number);
    if (devices.length === 1) return thread(devices[0].id, peer);
    setFinding(number);
    const last = await api
      .get<Page<Conversation>>(`/api/conversations?q=${encodeURIComponent(peer)}&pageSize=30`)
      .then((r) => r.items.find((c) => c.peer === peer && devices.some((d) => d.id === c.deviceId)))
      .catch(() => undefined);
    if (!here.current) return;
    setFinding(null);
    if (last) thread(last.deviceId, peer);
    else setWriting(peer);
  };

  if (!list.data)
    return list.isError ? (
      <LoadError query={list} />
    ) : (
      <div className="flex h-40 items-center justify-center">
        <Spinner />
      </div>
    );
  if (!list.data.items.length)
    return (
      <Empty icon={BookUser} title="还没有联系人">
        存了名字，来电和短信就会显示是谁
      </Empty>
    );
  if (!items.length) return <Empty icon={Search} title="没有找到联系人" />;
  return (
    <>
      <Card>
        <ul>
          {items.map((c) => (
            <li key={c.id} className="group flex items-center gap-3 pl-4">
              <NameAvatar src={c.avatar} name={c.name} />
              <div className="flex min-w-0 flex-1 items-center gap-1 border-line py-2.5 pr-1 group-not-last:border-b">
                <div className="min-w-0 flex-1">
                  <p className="flex items-baseline gap-2">
                    <span className="truncate text-[15px] font-medium">{c.name}</span>
                    {c.note && <span className="truncate text-[13px] text-subtle">{c.note}</span>}
                  </p>
                  <p className="truncate text-[13px] text-muted tabular-nums">{phoneNumber(c.number)}</p>
                </div>
                {devices.length > 0 && <IconButton icon={MessageSquare} label="发短信" aria-busy={finding === c.number || undefined} onClick={() => message(c.number)} accent className={clsx(finding === c.number && "opacity-40")} />}
                <IconButton icon={Phone} label="打电话" onClick={() => call(c.number)} accent />
                <MoreMenu
                  items={[
                    { icon: Pencil, label: "编辑", run: () => onEdit(c) },
                    { icon: Trash2, label: "删除", danger: true, run: () => setConfirm(c) },
                  ]}
                />
              </div>
            </li>
          ))}
        </ul>
      </Card>
      {writing && <NewMessageModal status={status} defaultDevice="" number={writing} onClose={() => setWriting(null)} onSent={(m) => thread(m.deviceId, m.peer)} />}
      <ConfirmModal
        open={!!confirm}
        onClose={() => setConfirm(null)}
        danger
        title={`删除联系人“${confirm?.name}”？`}
        description="短信和通话记录还在，只是不再显示这个名字"
        confirmLabel="删除"
        onConfirm={async () => {
          try {
            await api.del(`/api/contacts/${confirm!.id}`);
            qc.invalidateQueries();
          } catch (e) {
            toast.error((e as Error).message);
          }
          setConfirm(null);
        }}
      />
    </>
  );
}

function Yellow({ q, pages, onSave, onEdit }: { q: string; pages: UseQueryResult<YellowPages>; onSave: (c: ContactDraft) => void; onEdit: (o: YellowOrg) => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const actions = useActions();
  const [confirm, setConfirm] = useState<{ org: YellowOrg; restore: boolean } | null>(null);
  const groups = useMemo(() => {
    const out = new Map<string, YellowOrg[]>();
    for (const o of pages.data?.orgs ?? []) {
      if (!matches(q, o.name, o.category, ...o.numbers.map((n) => n.number))) continue;
      out.set(o.category, [...(out.get(o.category) ?? []), o]);
    }
    for (const orgs of out.values()) orgs.sort((a, b) => byName(a.name, b.name));
    return [...out].sort(([a], [b]) => byName(a, b));
  }, [pages.data, q]);

  const run = async (p: Promise<unknown>, done: string) => {
    try {
      await p;
      toast.ok(done);
      qc.invalidateQueries();
    } catch (e) {
      toast.error((e as Error).message);
    }
  };

  if (!pages.data)
    return pages.isError ? (
      <LoadError query={pages} />
    ) : (
      <div className="flex h-40 items-center justify-center">
        <Spinner />
      </div>
    );
  const hidden = pages.data.hidden.length;
  return (
    <div className="space-y-5">
      {groups.length === 0 && <Empty icon={Search} title="黄页里没有找到" />}
      {groups.map(([category, orgs]) => (
        <section key={category}>
          <h3 className="mb-2 text-[13px] font-medium text-muted">{category}</h3>
          <Card>
            <ul>
              {orgs.map((o) => (
                <li key={o.builtin ?? `own-${o.id}`} className="group flex items-center gap-3 pl-4">
                  <NameAvatar src={o.logo} name={o.name} size="sm" />
                  <div className="flex min-w-0 flex-1 items-center border-line py-2 pr-1 group-not-last:border-b">
                    <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-4">
                      <span className={clsx("flex flex-1 items-baseline gap-2", o.edited || !o.builtin ? "min-w-44" : "min-w-28")}>
                        <span className="truncate text-[15px]">{o.name}</span>
                        {(o.edited || !o.builtin) && <span className="shrink-0 text-xs text-subtle">{o.builtin ? "改过" : "自己加的"}</span>}
                      </span>
                      <span className="ml-auto flex flex-wrap justify-end gap-x-3">
                        {o.numbers.map((n) => (
                          <span key={n.number} className="group/n inline-flex items-center text-[13px] tabular-nums">
                            <button type="button" title="打电话" onClick={() => actions.call(n.number)} className="shrink-0 py-1 whitespace-nowrap text-accent hover:underline">
                              {phoneNumber(n.number)}
                            </button>
                            {n.label && <span className="ml-1 min-w-0 text-subtle">{n.label}</span>}
                            <button
                              type="button"
                              title="存成我的联系人"
                              aria-label={`把 ${n.number} 存成我的联系人`}
                              onClick={() => onSave({ name: n.label ? `${o.name} ${n.label}` : o.name, number: n.number, note: "", avatar: o.logo })}
                              className="shrink-0 p-1.5 text-subtle transition group-hover/n:opacity-100 hover:text-accent focus-visible:opacity-100 hoverable:opacity-0"
                            >
                              <UserPlus className="size-3.5" />
                            </button>
                          </span>
                        ))}
                      </span>
                    </div>
                    <MoreMenu
                      items={[
                        { icon: Pencil, label: "编辑", run: () => onEdit(o) },
                        ...(o.edited ? [{ icon: RotateCcw, label: "恢复内置", run: () => setConfirm({ org: o, restore: true }) }] : []),
                        { icon: Trash2, label: "删除", danger: true, run: () => setConfirm({ org: o, restore: false }) },
                      ]}
                    />
                  </div>
                </li>
              ))}
            </ul>
          </Card>
        </section>
      ))}
      {pages.data && (
        <p className="text-xs text-subtle">
          {hidden > 0 && (
            <>
              删掉了 {hidden} 个内置机构，
              <button type="button" className="text-accent hover:underline" onClick={() => run(api.post("/api/yellowpages/unhide"), "已恢复")}>
                全部恢复
              </button>
              。{" "}
            </>
          )}
          数据来自{" "}
          <a href={pages.data.source.split("@")[0]} target="_blank" rel="noreferrer" className="hover:underline">
            metowolf/vCards
          </a>
          （MIT 许可）
        </p>
      )}
      <ConfirmModal
        open={!!confirm}
        onClose={() => setConfirm(null)}
        danger={!confirm?.restore}
        title={confirm?.restore ? `把“${confirm.org.name}”恢复成内置的样子？` : `从黄页删除“${confirm?.org.name}”？`}
        description={confirm?.restore ? "你对名称、分类、号码和图标的修改都会丢掉" : confirm?.org.builtin ? "这些号码不再显示机构名称。可以在列表底部恢复。" : "这些号码不再显示机构名称"}
        confirmLabel={confirm?.restore ? "恢复" : "删除"}
        onConfirm={() => {
          const o = confirm!.org;
          setConfirm(null);
          void run(o.builtin && !confirm!.restore ? api.post("/api/yellowpages/hide", { builtin: o.builtin }) : api.del(`/api/yellowpages/orgs/${o.id}`), confirm!.restore ? "已恢复" : "已删除");
        }}
      />
    </div>
  );
}

// ImportModal confirms an import of a picked file: a vCard file into the
// contacts, or an exported yellow pages file.
function ImportModal({ kind, text, onClose, onAgain }: { kind: Tab; text: string; onClose: () => void; onAgain: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [overwrite, setOverwrite] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const yellow = useMemo(() => {
    if (kind !== "yellow") return null;
    try {
      return JSON.parse(text) as { orgs?: unknown[] };
    } catch {
      return {};
    }
  }, [kind, text]);
  const count = kind === "mine" ? (text.match(/^BEGIN:VCARD/gim) ?? []).length : (yellow?.orgs?.length ?? 0);

  const start = async () => {
    setBusy(true);
    setError("");
    try {
      const r = await (kind === "mine" ? api.post<ImportResult>("/api/contacts/import", { vcf: text, overwrite }) : api.post<ImportResult>("/api/yellowpages/import", yellow));
      const done = [r.added && `新加了 ${r.added} 个`, r.updated && `更新了 ${r.updated} 个`, r.skipped && `跳过 ${r.skipped} 个`].filter(Boolean).join("，");
      if (done) toast.ok(done);
      else toast.info("没有可导入的");
      qc.invalidateQueries();
      onClose();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      open
      onClose={onClose}
      title={kind === "mine" ? "导入联系人" : "导入黄页"}
      description={
        kind === "mine"
          ? "一个人有几个号码，就存成几个联系人"
          : "同名机构会改成文件里的样子，其他的不动"
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            取消
          </Button>
          {count ? (
            <Button variant="primary" loading={busy} onClick={start} data-autofocus>
              导入
            </Button>
          ) : (
            <Button variant="primary" onClick={onAgain} data-autofocus>
              重新选文件
            </Button>
          )}
        </>
      }
    >
      <p className="text-sm">{count ? `文件里有 ${count} 个${kind === "mine" ? "联系人" : "机构"}` : kind === "mine" ? "文件里没有联系人。请选 iPhone、安卓或 Google 通讯录导出的 .vcf 文件。" : "这不是号码托管导出的黄页文件"}</p>
      {kind === "mine" && count > 0 && (
        <div className="flex items-center justify-between gap-4 text-sm">
          存过的号码，名字、备注、头像都换成文件里的
          <Switch checked={overwrite} onChange={setOverwrite} label="存过的号码，名字、备注、头像都换成文件里的" />
        </div>
      )}
      {error && <p className="text-sm text-bad">{error}</p>}
    </Modal>
  );
}
