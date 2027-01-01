import { useEffect, useRef, useState } from "react";
import { Mic, MicOff } from "lucide-react";
import { micConstraints, preferredInput, setPreferredInput } from "../lib/callAudio";
import { Alert, Button, Select } from "./ui";

// MicCheck lets the user pick the microphone and see its level without a
// call, so a silent input is found before the other side complains.
export function MicCheck() {
  const [inputs, setInputs] = useState<MediaDeviceInfo[]>([]);
  const [choice, setChoice] = useState(preferredInput());
  const [testing, setTesting] = useState(false);
  const [level, setLevel] = useState(0);
  const [peak, setPeak] = useState(0);
  const [error, setError] = useState("");
  const stop = useRef<() => void>(() => {});

  const refresh = async () => {
    try {
      const all = await navigator.mediaDevices.enumerateDevices();
      setInputs(all.filter((d) => d.kind === "audioinput"));
    } catch {
      setInputs([]);
    }
  };
  useEffect(() => {
    refresh();
    return () => stop.current();
  }, []);

  const start = async () => {
    stop.current();
    setError("");
    setPeak(0);
    if (!window.isSecureContext) {
      setError(`浏览器只允许在 HTTPS 或 localhost 下使用麦克风，请用 https:// 开头的地址打开`);
      return;
    }
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: micConstraints() });
      // Labels are only readable after permission was granted.
      refresh();
      const ctx = new AudioContext();
      const analyser = ctx.createAnalyser();
      analyser.fftSize = 1024;
      ctx.createMediaStreamSource(stream).connect(analyser);
      const buf = new Float32Array(analyser.fftSize);
      let raf = 0;
      const tick = () => {
        analyser.getFloatTimeDomainData(buf);
        let p = 0;
        for (const v of buf) p = Math.max(p, Math.abs(v));
        setLevel(p);
        setPeak((x) => Math.max(x, p));
        raf = requestAnimationFrame(tick);
      };
      tick();
      setTesting(true);
      stop.current = () => {
        cancelAnimationFrame(raf);
        stream.getTracks().forEach((t) => t.stop());
        ctx.close().catch(() => {});
        setTesting(false);
        setLevel(0);
      };
    } catch (e) {
      const name = (e as DOMException)?.name;
      setError(name === "NotAllowedError" ? "麦克风权限被拒绝，请在浏览器地址栏左侧的站点设置里允许麦克风" : name === "NotFoundError" || name === "OverconstrainedError" ? "找不到这个麦克风，请换一个" : "无法打开麦克风");
    }
  };

  const pick = (id: string) => {
    setChoice(id);
    setPreferredInput(id);
    if (testing) setTimeout(start, 0);
  };

  const silent = testing && peak < 0.002;
  return (
    <div className="space-y-3">
      <Select value={choice} onChange={(e) => pick(e.target.value)} aria-label="麦克风">
        <option value="">系统默认麦克风</option>
        {inputs
          .filter((d) => d.deviceId && d.deviceId !== "default")
          .map((d, i) => (
            <option key={d.deviceId} value={d.deviceId}>
              {d.label || `麦克风 ${i + 1}（授权后显示名称）`}
            </option>
          ))}
      </Select>
      <div className="flex items-center gap-3">
        <Button size="sm" icon={testing ? MicOff : Mic} onClick={testing ? () => stop.current() : start}>
          {testing ? "停止" : "说句话试试"}
        </Button>
        <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-line" role="meter" aria-label="麦克风音量" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.min(100, Math.round(level * 140))}>
          <div className="h-full bg-ok-fill transition-[width] duration-75" style={{ width: `${Math.min(100, Math.round(level * 140))}%` }} />
        </div>
      </div>
      {silent && (
        <Alert tone="warn" title="没有声音">
          在 macOS 的“系统设置 → 隐私与安全性 → 麦克风”里打开浏览器，再到“声音 → 输入”确认选对了麦克风、音量不为 0；或者在上面换一个。
        </Alert>
      )}
      {error && <p className="text-xs text-bad">{error}</p>}
    </div>
  );
}
