import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "../lib/api";
import { Field, Input, Switch } from "./ui";

type Usage = { count: number; bytes: number };
export type RecordingPlan = Usage & { keepDays: number; confirmation: string };
export const forever = -1;
export const recordingQuery = ["recording-usage"] as const;

function size(bytes: number) {
  const units = ["字节", "KB", "MB", "GB", "TB", "PB"];
  let unit = 0;
  while (bytes >= 1000 && unit < units.length - 1) {
    bytes /= 1000;
    unit++;
  }
  return bytes.toLocaleString("zh-CN", { maximumFractionDigits: 2 }) + " " + units[unit];
}

export function deletionMessage(plan: RecordingPlan) {
  return `将删除 ${plan.keepDays} 天前的 ${plan.count} 个录音（共 ${size(plan.bytes)}），删除后无法恢复。通话文字记录会保留。`;
}

export async function previewRetention(current: number, days: number) {
  if (days === forever) return null;
  if (!Number.isInteger(days) || days < 1 || days > 3650) throw new Error("录音保留天数需要在 1 到 3650 之间");
  if (current !== forever && days >= current) return null;
  const plan = await api.get<RecordingPlan>("/api/settings/recordings?keepDays=" + days);
  if (!plan.confirmation || plan.keepDays !== days || !Number.isSafeInteger(plan.count) || !Number.isSafeInteger(plan.bytes)
      || plan.count < 0 || plan.bytes < 0) throw new Error("无法确认要删除的录音，请稍后再试");
  return plan;
}

export function RecordingRetention({ days, onChange }: { days: number; onChange: (value: number) => void }) {
  const { data } = useQuery({ queryKey: recordingQuery, queryFn: () => api.get<Usage>("/api/settings/recordings"), retry: false });
  const [finite, setFinite] = useState(days > 0 ? days : 90);
  const keep = days === forever;
  const usage = data ? `录音共 ${data.count} 个，占用 ${size(data.bytes)}。` : "";
  return (
    <Field label="录音保留天数" htmlFor="recording-days" hint={usage + (keep ? "录音不会自动删除。" : "超过天数的录音自动删除，通话文字记录保留。")}>
      <div className="flex flex-wrap items-center gap-3">
        <Input id="recording-days" className="min-w-24 flex-1" type="number" min={1} max={3650}
          disabled={keep} value={keep ? "" : days || ""}
          onChange={(e) => onChange(Math.max(0, Number(e.target.value) || 0))} />
        <div className="flex items-center gap-2 text-sm">
          永久保留
          <Switch label="永久保留" checked={keep} onChange={(on) => {
            if (on && days > 0) setFinite(days);
            onChange(on ? forever : finite);
          }} />
        </div>
      </div>
    </Field>
  );
}
