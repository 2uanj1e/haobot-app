import clsx from "clsx";
import { useMemo, useState } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { ScrollText } from "lucide-react";
import { api, type ClassifyLog, type Page } from "../lib/api";
import { shortTime } from "../lib/format";
import { Button, Empty, Modal, Segmented, Spinner } from "./ui";
import { ClassifyLogDetail, sourceText } from "./ClassifyLog";

type Filter = "all" | "llm" | "manual" | "failed";

// ClassifyLogList pages through classification attempts, so every model call
// and rule decision can be inspected. It is shown inside a collapsed section,
// so it only loads and refreshes while open.
export function ClassifyLogList() {
  const [filter, setFilter] = useState<Filter>("all");
  const [open, setOpen] = useState<ClassifyLog | null>(null);
  const list = useInfiniteQuery({
    queryKey: ["classify-logs", filter],
    queryFn: ({ pageParam }) => {
      const p = new URLSearchParams({ page: String(pageParam), pageSize: "30" });
      if (filter === "failed") p.set("failed", "1");
      else if (filter !== "all") p.set("source", filter);
      return api.get<Page<ClassifyLog>>(`/api/classify/logs?${p}`);
    },
    initialPageParam: 1,
    getNextPageParam: (last) => (last.page * last.pageSize < last.total ? last.page + 1 : undefined),
    refetchInterval: 15000,
  });
  const items = useMemo(() => list.data?.pages.flatMap((p) => p.items) ?? [], [list.data]);
  const total = list.data?.pages[0]?.total ?? 0;

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <Segmented
          size="sm"
          label="哪些记录"
          value={filter}
          onChange={setFilter}
          options={[
            { value: "all", label: "全部" },
            { value: "llm", label: "大模型" },
            { value: "manual", label: "手动" },
            { value: "failed", label: "失败" },
          ]}
        />
        <span className="text-[13px] text-muted tabular-nums">{total} 条</span>
      </div>
      <div>
        {list.isPending ? (
          <Spinner />
        ) : items.length === 0 ? (
          <Empty icon={ScrollText} title="还没有记录" />
        ) : (
          <div className="scroll-thin max-h-[28rem] overflow-y-auto">
            <ul className="divide-y divide-line">
              {items.map((l) => (
                <li key={l.id}>
                  <button type="button" onClick={() => setOpen(l)} className="flex w-full items-baseline gap-3 py-2 text-left text-[13px] hover:text-accent">
                    <span className="w-14 shrink-0 text-subtle tabular-nums">{shortTime(l.at)}</span>
                    <span className="min-w-0 flex-1 truncate">
                      <span className="font-medium">{l.sender || `#${l.messageId}`}</span>
                      <span className="text-muted"> {l.body ? l.body.replace(/\s+/g, " ") : "（短信已删除）"}</span>
                    </span>
                    <span className={clsx("shrink-0", l.error && "text-bad")} title={l.error || l.rule || sourceText(l)}>
                      {l.error ? "没分成" : l.category}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
            {list.hasNextPage && (
              <div className="pt-2 text-center">
                <Button size="sm" variant="ghost" loading={list.isFetchingNextPage} onClick={() => list.fetchNextPage()}>
                  加载更多
                </Button>
              </div>
            )}
          </div>
        )}
      </div>
      {open && (
        <Modal
          open
          size="lg"
          onClose={() => setOpen(null)}
          title="分类记录"
          description={open.body ? `${open.sender}：${open.body}` : "对应的短信已删除"}
          footer={
            <Button onClick={() => setOpen(null)} data-autofocus>
              关闭
            </Button>
          }
        >
          <div className="scroll-thin -mx-1 max-h-[60vh] overflow-y-auto px-1">
            <ClassifyLogDetail l={open} />
          </div>
        </Modal>
      )}
    </div>
  );
}
