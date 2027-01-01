import { useEffect, useRef, useState } from "react";
import { Mic, MicOff } from "lucide-react";
import { callAudio, micConstraints, micFailure, micTrouble, preferredInput, setPreferredInput, useCallAudio } from "../lib/callAudio";
import { useLasting } from "../lib/useLasting";
import { Popover } from "./Popover";
import { Button, Radio } from "./ui";

// An iPad calls itself a Mac too, but has a touch screen.
const onMac = /^Mac/.test(navigator.platform) && !navigator.maxTouchPoints;

// useInputs lists the microphones, also when one gets plugged in. Their names
// can only be read once the browser allows the microphone.
function useInputs(allowed: boolean): MediaDeviceInfo[] {
  const [inputs, setInputs] = useState<MediaDeviceInfo[]>([]);
  useEffect(() => {
    const { mediaDevices } = navigator;
    if (!mediaDevices) return; // not HTTPS
    const list = () =>
      mediaDevices.enumerateDevices().then(
        (all) => setInputs(all.filter((d) => d.kind === "audioinput" && d.deviceId && d.deviceId !== "default")),
        () => setInputs([]),
      );
    void list();
    mediaDevices.addEventListener("devicechange", list);
    return () => mediaDevices.removeEventListener("devicechange", list);
  }, [allowed]);
  return inputs;
}

// MicPicker chooses the microphone. The chosen one can be pressed again: it may
// have been plugged in only now.
function MicPicker({ inputs, onPicked }: { inputs: MediaDeviceInfo[]; onPicked: () => void }) {
  const [choice, setChoice] = useState(preferredInput);
  const pick = (id: string) => {
    setChoice(id);
    setPreferredInput(id);
    onPicked();
  };
  const options = [{ id: "", name: "系统默认麦克风" }, ...inputs.map((d, i) => ({ id: d.deviceId, name: d.label || `麦克风 ${i + 1}（授权后显示名称）` }))];
  return (
    <div role="radiogroup" aria-label="麦克风" className="divide-y divide-line">
      {options.map((o) => (
        <button key={o.id} type="button" role="radio" aria-checked={o.id === choice} onClick={() => pick(o.id)} className="flex w-full items-center gap-3 py-2 text-left text-sm hover:text-accent focus-visible:outline-2 focus-visible:outline-accent">
          <Radio on={o.id === choice} />
          <span className="min-w-0 break-words">{o.name}</span>
        </button>
      ))}
    </div>
  );
}

// MicSwitch changes the microphone from the call bar.
export function MicSwitch() {
  const anchor = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const inputs = useInputs(true);
  const picked = () => {
    setOpen(false);
    callAudio.restartMicrophone();
  };
  return (
    <>
      <button ref={anchor} type="button" aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(!open)} className="ml-2 text-accent hover:underline">
        换麦克风
      </button>
      <Popover anchor={anchor} open={open} onClose={() => setOpen(false)} width={280}>
        <div className="px-2 py-0.5">
          <MicPicker inputs={inputs} onPicked={picked} />
          {onMac && <p className="border-t border-line pt-2 pb-1 text-xs text-muted">还没声音？到“系统设置 → 隐私与安全性 → 麦克风”打开这个浏览器，再看“声音 → 输入”的音量</p>}
        </div>
      </Popover>
    </>
  );
}

// MicCheck lets the user pick the microphone and see its level without a
// call, so a silent input is found before the other side complains.
export function MicCheck() {
  const [testing, setTesting] = useState(false);
  const [level, setLevel] = useState(0);
  const [peak, setPeak] = useState(0);
  const [error, setError] = useState("");
  const stop = useRef<() => void>(() => {});
  const turn = useRef(0); // only the last start goes on, and none once this is gone
  const inputs = useInputs(testing);
  const call = useCallAudio();

  useEffect(
    () => () => {
      turn.current++;
      stop.current();
    },
    [],
  );

  const start = async () => {
    const own = ++turn.current;
    stop.current();
    setError("");
    setPeak(0);
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: micConstraints() });
      if (own !== turn.current) {
        stream.getTracks().forEach((t) => t.stop());
        return;
      }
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
      if (own === turn.current) setError(micTrouble[micFailure(e)]);
    }
  };

  const picked = () => {
    if (testing) void start();
    // A call that is up changes too, but not while it only listens to the AI.
    if (call.micOk || call.micProblem) callAudio.restartMicrophone();
  };

  const silent = useLasting(testing && peak < 0.002, 1500);
  return (
    <div className="space-y-3">
      <MicPicker inputs={inputs} onPicked={picked} />
      <div className="flex items-center gap-3">
        <Button size="sm" icon={testing ? MicOff : Mic} onClick={testing ? () => stop.current() : start}>
          {testing ? "停止" : "说句话试试"}
        </Button>
        <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-line" role="meter" aria-label="麦克风音量" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.min(100, Math.round(level * 140))}>
          <div className="h-full bg-ok-fill transition-[width] duration-75" style={{ width: `${Math.min(100, Math.round(level * 140))}%` }} />
        </div>
      </div>
      {silent && (
        <p role="status" className="text-[13px] text-warn">
          没有声音。换一个麦克风试试，或到系统设置里看看有没有允许浏览器用麦克风{onMac && "（系统设置 → 隐私与安全性 → 麦克风）"}
        </p>
      )}
      {error && <p className="text-[13px] text-bad">{error}</p>}
    </div>
  );
}
