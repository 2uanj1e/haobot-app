import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type AssistantConfig } from "../lib/api";
import { assistantQuery } from "../lib/queries";
import { saveAssistant } from "./AssistantSettings";
import { useAtOnce } from "./SaveBar";
import { Card, CardBody, CardHeader, Choices, ConfirmModal, Field, LoadError, Segmented, Spinner, useToast } from "./ui";

type Usage = { count: number; bytes: number };
type RecordingPlan = Usage & { keepDays: number; confirmation: string };
const forever = -1;
const usualDays = [7, 30, 90, 180, 365];

function size(bytes: number) {
  const units = ["字节", "KB", "MB", "GB", "TB", "PB"];
  let unit = 0;
  while (bytes >= 1000 && unit < units.length - 1) {
    bytes /= 1000;
    unit++;
  }
  return bytes.toLocaleString("zh-CN", { maximumFractionDigits: 2 }) + " " + units[unit];
}

async function previewRetention(current: number, days: number) {
  if (days === forever) return null;
  if (!Number.isInteger(days) || days < 1 || days > 3650) throw new Error("录音保留几天要在 1 到 3650 之间");
  if (current !== forever && days >= current) return null;
  const plan = await api.get<RecordingPlan>("/api/settings/recordings?keepDays=" + days);
  if (!plan.confirmation || plan.keepDays !== days || !Number.isSafeInteger(plan.count) || !Number.isSafeInteger(plan.bytes)
      || plan.count < 0 || plan.bytes < 0) throw new Error("无法确认要删除的录音，请稍后再试");
  return plan;
}

// RecordingSection is about the recordings of every call, the AI's and one's own.
export function RecordingSection() {
  const settings = useQuery(assistantQuery);
  const { data } = settings;
  if (!data) return <Card className="flex min-h-40 items-center justify-center">{settings.isError ? <LoadError query={settings} /> : <Spinner />}</Card>;
  return (
    <Card>
      <CardHeader title="通话录音" />
      <CardBody className="space-y-5">
        <Recorded saved={data} />
        <Retention saved={data.keepDays} />
      </CardBody>
    </Card>
  );
}

function Recorded({ saved }: { saved: AssistantConfig }) {
  const qc = useQueryClient();
  const [{ record }, change] = useAtOnce(saved, (patch) => saveAssistant(qc, patch));
  return (
    <Field label="录哪些电话" group hint={record === "off" ? undefined : "有的地方法规要求先告诉对方在录音"}>
      <Segmented
        label="录哪些电话"
        value={record}
        onChange={(record) => change({ record })}
        options={[
          { value: "off", label: "不录" },
          { value: "assistant", label: "只录 AI 接的" },
          { value: "all", label: "全录" },
        ]}
      />
    </Field>
  );
}

function Retention({ saved }: { saved: number }) {
  const qc = useQueryClient();
  const toast = useToast();
  const { data } = useQuery({ queryKey: ["recording-usage"], queryFn: () => api.get<Usage>("/api/settings/recordings"), retry: false });
  const [picked, setPicked] = useState<number | null>(null); // until it is saved
  const [asking, setAsking] = useState<RecordingPlan | null>(null);
  const [busy, setBusy] = useState(false);
  const days = picked ?? saved;

  const close = () => {
    setPicked(null);
    setAsking(null);
  };
  // A shorter time deletes recordings now: it asks first when there are any.
  const keep = async (keepDays: number, agreed?: RecordingPlan) => {
    setPicked(keepDays);
    setBusy(true);
    try {
      const plan = agreed ?? (await previewRetention(saved, keepDays));
      if (plan && plan.count > 0 && !agreed) return setAsking(plan);
      await saveAssistant(qc, { keepDays, recordingConfirmation: plan?.confirmation });
      close();
    } catch (e) {
      close();
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
    void qc.invalidateQueries({ queryKey: ["recording-usage"] });
  };

  const usage = data && (data.count > 0 ? `录音共 ${data.count} 个，占用 ${size(data.bytes)}` : "还没有录音");
  const expiry = "到期自动删，找不回来，文字记录还在";
  const usual = [...new Set([...usualDays, saved])].filter((d) => d !== forever).sort((a, b) => a - b);
  return (
    <>
      <fieldset disabled={busy} className="min-w-0">
        <Field label="录音保留几天" group hint={days === forever ? usage : usage ? `${usage}。${expiry}。` : expiry}>
          <Choices
            label="录音保留几天"
            className="max-w-lg grid-cols-3!"
            value={String(days)}
            onChange={(v) => Number(v) !== saved && void keep(Number(v))}
            options={[...usual.map((d) => ({ value: String(d), label: `${d} 天` })), { value: String(forever), label: "永久保留" }]}
          />
        </Field>
      </fieldset>
      <ConfirmModal
        open={asking !== null}
        onClose={close}
        onConfirm={() => asking && void keep(asking.keepDays, asking)}
        title="缩短录音保留期限？"
        description={asking && `将删除 ${asking.keepDays} 天前的 ${asking.count} 个录音（共 ${size(asking.bytes)}），删除后找不回来。通话文字记录会保留。`}
        confirmLabel="删除并更改"
        danger
        loading={busy}
      />
    </>
  );
}
