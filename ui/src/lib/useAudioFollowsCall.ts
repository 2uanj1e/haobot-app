import { useEffect, useRef } from "react";
import { callAudio, type AudioPhase } from "./callAudio";

// Dialing usually waits 4 s and can take 12 s before the call appears in status.
const dialGraceMs = 20_000;

export function useAudioFollowsCall(phase: AudioPhase, deviceId: string, hasCall: boolean): void {
  const seenCallDevice = useRef<string | null>(null);

  useEffect(() => {
    if (phase === "idle") {
      seenCallDevice.current = null;
      return;
    }
    if (hasCall) {
      seenCallDevice.current = deviceId;
      return;
    }
    if (seenCallDevice.current === deviceId) {
      seenCallDevice.current = null;
      callAudio.stop();
      return;
    }

    seenCallDevice.current = null;
    const timer = window.setTimeout(callAudio.stop, dialGraceMs);
    return () => window.clearTimeout(timer);
  }, [phase, deviceId, hasCall]);
}
