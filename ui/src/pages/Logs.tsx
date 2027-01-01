import clsx from "clsx";
import { useEffect, useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { ChevronLeft, ChevronRight, ChevronsLeft, ChevronsRight, ScrollText, Search, X } from "lucide-react";
import { api, type LogEvent } from "../lib/api";
import { dateTime } from "../lib/format";
import { useStatus } from "../lib/hooks";
import { knownDevices } from "../lib/devices";
import { Card, CopyButton, Empty, IconButton, Input, Segmented, Select, Spinner } from "../components/ui";
import { CardDot } from "../components/DeviceIdentity";

type Level = "" | "warn" | "error";

interface EventPage {
  items: LogEvent[];
  total: number;
  page: number;
  pageSize: number;
  counts: Record<LogEvent["level"], number>;
}

const pad = (n: number) => String(n).padStart(2, "0");

function clock(iso: string): string {
  const d = new Date(iso);
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

// dayLabel names the day an event belongs to, for the group headers.
function dayLabel(iso: string): string {
  const d = new Date(iso);
  const today = new Date();
  const start = new Date(today.getFullYear(), today.getMonth(), today.getDate()).getTime();
  const t = new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const week = "周" + "日一二三四五六"[d.getDay()];
  if (t === start) return `今天，${week}`;
  if (t === start - 86400000) return `昨天，${week}`;
  return `${d.getMonth() + 1} 月 ${d.getDate()} 日，${week}`;
}

// splitDevice separates the 【device】 prefix that device events carry.
function splitDevice(text: string): { device: string; text: string } {
  const m = /^【([^】]+)】([\s\S]*)$/.exec(text);
  return m ? { device: m[1], text: m[2] } : { device: "", text };
}

export function Logs() {
  const { data: status } = useStatus();
  const [level, setLevel] = useState<Level>("");
  const [search, setSearch] = useState("");
  const [q, setQ] = useState("");
  const [page, setPage] = useState(1);
  const [size, setSize] = useState(50);
  const devices = knownDevices(status);

  useEffect(() => {
    const t = setTimeout(() => {
      setQ(search.trim());
      setPage(1);
    }, 300);
    return () => clearTimeout(t);
  }, [search]);

  const { data, isPending, isFetching } = useQuery({
    queryKey: ["events", "page", level, q, page, size],
    queryFn: () => {
      const p = new URLSearchParams({ page: String(page), pageSize: String(size) });
      if (level) p.set("level", level);
      if (q) p.set("q", q);
      return api.get<EventPage>(`/api/events?${p}`);
    },
    placeholderData: keepPreviousData,
  });
  const pages = data ? Math.max(1, Math.ceil(data.total / data.pageSize)) : 1;
  const counts = data?.counts ?? { info: 0, warn: 0, error: 0 };
  const pick = (l: Level) => {
    setLevel(l);
    setPage(1);
  };
  const go = (p: number) => {
    setPage(p);
    window.scrollTo({ top: 0 });
  };

  // Group the page by day, keeping the order.
  const groups: { day: string; items: LogEvent[] }[] = [];
  for (const e of data?.items ?? []) {
    const day = dayLabel(e.at);
    if (groups.at(-1)?.day !== day) groups.push({ day, items: [] });
    groups.at(-1)!.items.push(e);
  }

  return (
    <div className="space-y-5">
      <h1 className="text-[28px] font-semibold tracking-tight">日志</h1>
      <div className="flex flex-wrap items-center gap-3">
        <Segmented
          label="级别"
          value={level}
          onChange={pick}
          options={[
            { value: "", label: "全部" },
            { value: "warn", label: <Tally label="警告" n={counts.warn + counts.error} />, title: "警告和错误" },
            { value: "error", label: <Tally label="错误" n={counts.error} /> },
          ]}
        />
        {devices.length > 1 && (
          <Segmented
            label="哪张卡"
            value={devices.find((d) => search === `【${d.name}】`)?.name ?? ""}
            onChange={(name) => setSearch(name ? `【${name}】` : "")}
            options={[{ value: "", label: "全部卡" }, ...devices.map((d) => ({ value: d.name, label: <CardLabel id={d.id} name={d.name} />, title: d.name }))]}
          />
        )}
        <div className="relative min-w-48 flex-1">
          <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-subtle" />
          <Input value={search} onChange={(e) => setSearch(e.target.value)} placeholder="搜索" aria-label="搜索日志" className="h-9! pl-9" />
          {isFetching && !isPending ? <Spinner className="absolute top-2.5 right-2.5 size-4" /> : search && <IconButton icon={X} label="清除搜索" onClick={() => setSearch("")} className="absolute top-0 right-0" />}
        </div>
      </div>

      <Card>
        {isPending ? (
          <div className="flex h-48 items-center justify-center">
            <Spinner />
          </div>
        ) : !data || data.items.length === 0 ? (
          <Empty icon={ScrollText} title={q || level ? "没有符合条件的日志" : "还没有日志"} />
        ) : (
          <div className="px-5 pb-2">
            {groups.map((g) => (
              <section key={g.day}>
                <h2 className="pt-4 pb-1 text-[13px] font-medium text-muted">{g.day}</h2>
                <ol className="divide-y divide-line">
                  {g.items.map((e) => {
                    const { device, text } = splitDevice(e.text);
                    const dev = device ? devices.find((d) => d.name === device) : undefined;
                    return (
                      <li key={e.id} className="group flex items-baseline gap-3 py-2 text-[13px] leading-relaxed">
                        <span className="w-14 shrink-0 text-subtle tabular-nums" title={dateTime(e.at)}>
                          {clock(e.at)}
                        </span>
                        <span className="min-w-0 flex-1 break-words">
                          {device && (devices.length > 1 || !dev) && (
                            <button type="button" onClick={() => setSearch(`【${device}】`)} className="mr-2 inline-flex align-baseline hover:opacity-70" title={`只看${device}`} aria-label={`只看${device}`}>
                              {dev ? <CardDot id={dev.id} size="sm" className="translate-y-[3px]" /> : <span className="text-muted">{device}</span>}
                            </button>
                          )}
                          {e.level !== "info" && <span className={clsx("mr-2 font-semibold", e.level === "error" ? "text-bad" : "text-warn")}>{e.level === "error" ? "错误" : "警告"}</span>}
                          {text}
                        </span>
                        <span className="hidden shrink-0 opacity-0 transition group-focus-within:opacity-100 group-hover:opacity-100 sm:block">
                          <CopyButton text={`${dateTime(e.at)} [${e.level}] ${e.text}`} className="h-6 px-2" />
                        </span>
                      </li>
                    );
                  })}
                </ol>
              </section>
            ))}
          </div>
        )}

        {data && data.total > 0 && (
          <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line px-5 py-2 text-[13px] text-muted">
            <span className="tabular-nums">{data.total} 条</span>
            <div className="flex items-center gap-1">
              <IconButton icon={ChevronsLeft} label="第一页" disabled={page <= 1} onClick={() => go(1)} />
              <IconButton icon={ChevronLeft} label="上一页" disabled={page <= 1} onClick={() => go(page - 1)} />
              <span className="px-2 whitespace-nowrap tabular-nums">
                {page} / {pages}
              </span>
              <IconButton icon={ChevronRight} label="下一页" disabled={page >= pages} onClick={() => go(page + 1)} />
              <IconButton icon={ChevronsRight} label="最后一页" disabled={page >= pages} onClick={() => go(pages)} />
              <div className="ml-2 w-28 max-sm:hidden">
                <Select
                  value={String(size)}
                  onChange={(e) => {
                    setSize(Number(e.target.value));
                    setPage(1);
                  }}
                  aria-label="每页条数"
                >
                  {[50, 100, 200].map((n) => (
                    <option key={n} value={n}>
                      每页 {n} 条
                    </option>
                  ))}
                </Select>
              </div>
            </div>
          </div>
        )}
      </Card>
    </div>
  );
}

function Tally({ label, n }: { label: string; n: number }) {
  return (
    <>
      {label}
      {n > 0 && <span className="font-normal text-muted tabular-nums">{n}</span>}
    </>
  );
}

function CardLabel({ id, name }: { id: string; name: string }) {
  return (
    <>
      <CardDot id={id} size="sm" />
      {name}
    </>
  );
}
