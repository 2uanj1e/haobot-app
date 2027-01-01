import clsx from "clsx";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown, ScrollText } from "lucide-react";
import { api, type ClassifyLog } from "../lib/api";
import { sourceLabel } from "../lib/categories";
import { dateTime } from "../lib/format";
import { usePrefs } from "../lib/prefs";
import { CopyButton, Empty, LoadError, Modal, Spinner } from "./ui";

// sourceText says who decided, or that nobody could.
export function sourceText(l: ClassifyLog): string {
  return l.error ? "没分出来" : (sourceLabel[l.source] ?? sourceLabel.rule);
}

// ClassifyLogDetail explains one attempt: the rule that fired, or what the
// model was sent. In pro mode, also the raw answer and how the request went.
export function ClassifyLogDetail({ l }: { l: ClassifyLog }) {
  const { pro } = usePrefs();
  const sure = `把握 ${Math.round(l.confidence * 100)}%`;
  return (
    <div className="space-y-3">
      <p className="flex flex-wrap items-baseline gap-x-2">
        <b className={clsx("text-[15px] font-semibold", l.error && "text-bad")}>{l.error ? "没分出来" : l.category}</b>
        <span className="text-[13px] text-muted">
          {!l.error && `${sourceText(l)}，`}
          {!pro && !l.error && l.source === "llm" && `${sure}，`}
          {dateTime(l.at)}
        </span>
      </p>
      {l.rule && l.source !== "manual" && <p className="text-[13px]">{l.rule}</p>}
      {l.error && <p className="text-[13px] text-bad">{l.error}</p>}
      {!pro && l.source === "llm" && <Block title="发给 AI 的（已去掉敏感信息）" text={l.prompt} />}
      {pro && l.source === "llm" && (
        <>
          <p className="text-[13px] text-muted">
            <span className="font-mono text-xs">{l.model}</span>，{l.latencyMs} 毫秒{!l.error && `，${sure}`}
            {l.endpoint && <span className="mt-0.5 block truncate font-mono text-[11px] text-subtle" title={l.endpoint}>POST {l.endpoint}</span>}
          </p>
          <div>
            <Block title="发给 AI 的（已去掉敏感信息）" text={l.prompt} open />
            <Block title="AI 的回复" text={l.reply || "（没有回复）"} open />
            <Block title="系统提示词" text={l.system} />
          </div>
        </>
      )}
    </div>
  );
}

function Block({ title, text, open: initial }: { title: string; text?: string; open?: boolean }) {
  const [open, setOpen] = useState(!!initial);
  if (!text) return null;
  return (
    <div className="border-t border-line py-1.5">
      <div className="flex items-center justify-between gap-2">
        <button type="button" onClick={() => setOpen(!open)} className="flex items-center gap-1.5 py-1 text-[13px] font-medium text-muted hover:text-fg">
          <ChevronDown className={clsx("size-3.5 transition", !open && "-rotate-90")} />
          {title}
        </button>
        <CopyButton text={text} />
      </div>
      {open && <pre className="scroll-thin max-h-56 overflow-auto pb-2 font-mono text-[11.5px] leading-relaxed break-all whitespace-pre-wrap">{text}</pre>}
    </div>
  );
}

// ClassificationModal lists every classification attempt of a message.
export function ClassificationModal({ messageId, onClose }: { messageId: number; onClose: () => void }) {
  const log = useQuery({
    queryKey: ["message", messageId, "classification"],
    queryFn: () => api.get<{ items: ClassifyLog[] }>(`/api/messages/${messageId}/classification`),
  });
  const items = log.data?.items ?? [];
  return (
    <Modal open size="lg" onClose={onClose} title="为什么这样分">
      <div className="space-y-5">
        {log.isPending ? (
          <Spinner />
        ) : log.isError && !log.data ? (
          <LoadError query={log} />
        ) : items.length === 0 ? (
          <Empty icon={ScrollText} title="没有分类记录">
            可能还在排队，或者是很早以前分的
          </Empty>
        ) : (
          items.map((l, i) => (
            <div key={l.id} className={clsx(i > 0 && "border-t border-line pt-5")}>
              {i === 1 && <p className="mb-2 text-[13px] text-muted">更早的</p>}
              <ClassifyLogDetail l={l} />
            </div>
          ))
        )}
      </div>
    </Modal>
  );
}
