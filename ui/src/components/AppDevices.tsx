import { memo, useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import qrcode from "qrcode-generator";
import { api } from "../lib/api";
import { ago } from "../lib/format";
import { Button, Card, CardBody, CardHeader, ConfirmModal, LoadError, Spinner, useToast } from "./ui";

interface AppDevice {
  id: number;
  name: string;
  createdAt: string;
  lastSeenAt: string;
}

interface Pairing {
  link: string | null;
  expiresAt: number;
  previousIds: Set<number>;
}

const PairingQR = memo(function PairingQR({ link }: { link: string }) {
  const qr = qrcode(0, "M");
  qr.addData(link);
  qr.make();
  const count = qr.getModuleCount();
  const size = count + 8;
  const squares: string[] = [];
  for (let row = 0; row < count; row++) {
    for (let col = 0; col < count; col++) {
      if (qr.isDark(row, col)) squares.push(`M${col + 4} ${row + 4}h1v1h-1z`);
    }
  }
  return (
    <svg role="img" aria-label="手机配对二维码" viewBox={`0 0 ${size} ${size}`}
      width={size * 4} height={size * 4} shapeRendering="crispEdges" className="mx-auto block h-auto max-w-full">
      <rect width={size} height={size} fill="white" />
      <path d={squares.join("")} fill="black" />
    </svg>
  );
});

export function AppDevices() {
  const toast = useToast();
  const [pairing, setPairing] = useState<Pairing | null>(null);
  const [starting, setStarting] = useState(false);
  const [selected, setSelected] = useState<AppDevice | null>(null);
  const [removing, setRemoving] = useState(false);
  const phones = useQuery({
    queryKey: ["app-devices"],
    queryFn: () => api.get<{ items: AppDevice[] }>("/api/app/devices"),
    refetchInterval: pairing?.link ? 3000 : false,
    refetchIntervalInBackground: true,
  });
  const { data, error, isPending, refetch } = phones;
  const failed = !!error && !data;

  useEffect(() => {
    if (!pairing) return;
    const added = data?.items.find((d) =>
      !pairing.previousIds.has(d.id) && (pairing.link !== null || Date.parse(d.createdAt) <= pairing.expiresAt)
    );
    if (added) {
      setPairing(null);
      toast.ok(`已添加 ${added.name}`);
    }
  }, [pairing, data, toast]);

  useEffect(() => {
    if (!pairing?.link) return;
    const timer = window.setTimeout(() => {
      setPairing({ ...pairing, link: null });
      // A phone may have joined between the last poll and expiry.
      void refetch();
    }, pairing.expiresAt - Date.now());
    return () => window.clearTimeout(timer);
  }, [pairing, refetch]);

  const start = async () => {
    setStarting(true);
    try {
      const current = await refetch({ throwOnError: true });
      if (!current.isSuccess) return;
      const previousIds = new Set(current.data.items.map((d) => d.id));
      const { code, expiresAt } = await api.post<{ code: string; expiresAt: string }>("/api/app/pairing");
      const params = new URLSearchParams({ server: window.location.origin, code });
      setPairing({ link: `phonehandoff://pair?${params}`, expiresAt: Date.parse(expiresAt), previousIds });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setStarting(false);
    }
  };

  const remove = async () => {
    if (!selected) return;
    setRemoving(true);
    try {
      await api.del(`/api/app/devices/${selected.id}`);
      setSelected(null);
      await refetch();
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setRemoving(false);
    }
  };

  const host = window.location.hostname.replace(/\.$/, "");
  const warn = window.location.protocol !== "https:" || host === "localhost" || host.startsWith("[") || /^\d+(\.\d+){3}$/.test(host);

  return (
    <Card>
      <CardHeader title="手机 App" />
      <CardBody className="space-y-4">
        {isPending && <Spinner />}
        {failed ? <LoadError query={phones} /> : error && <p role="alert" className="text-sm text-bad">{error.message}</p>}
        {data && data.items.length > 0 && (
          <ul className="divide-y divide-line">
            {data.items.map((d) => (
              <li key={d.id} className="flex items-center justify-between gap-3 py-2">
                <div className="min-w-0">
                  <div className="text-sm font-medium break-all">{d.name}</div>
                  <div className="text-xs text-muted">{ago(d.lastSeenAt)}用过</div>
                </div>
                <Button size="sm" variant="danger" className="-mr-3" onClick={() => setSelected(d)}>移除</Button>
              </li>
            ))}
          </ul>
        )}
        {pairing?.link ? (
          <div className="space-y-3 border-t border-line pt-5 text-center">
            <PairingQR link={pairing.link} />
            <p className="text-sm">用手机上的“号码托管”扫，10 分钟内有效，只能用一次</p>
            <div className="flex flex-wrap items-center justify-center gap-x-6 gap-y-2">
              {/* The app names this link when its camera can't be used. */}
              <a className="text-sm text-accent hover:underline hoverable:hidden" href={pairing.link}>在这台手机上打开</a>
              <Button size="sm" variant="ghost" onClick={() => setPairing(null)}>取消</Button>
            </div>
          </div>
        ) : failed ? null : warn ? (
          <p className="text-sm text-warn">手机 App 只能连有正式证书的域名。用那个 https 地址打开这里，才能添加手机。</p>
        ) : (
          <div className="flex items-center gap-3">
            {pairing && <span className="text-sm text-muted">二维码过期了</span>}
            <Button variant={data?.items.length === 0 ? "primary" : "secondary"} loading={starting} onClick={start}>
              {/* The app tells people to press it by this name. */}
              {pairing ? "再来一个" : "添加手机"}
            </Button>
          </div>
        )}
        <ConfirmModal open={selected !== null} onClose={() => setSelected(null)} onConfirm={remove}
          title={`移除“${selected?.name ?? ""}”？`} description="这台手机要重新扫码才能用"
          confirmLabel="移除" danger loading={removing} />
      </CardBody>
    </Card>
  );
}
