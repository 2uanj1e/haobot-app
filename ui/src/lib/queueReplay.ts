// These bytes stay with the alerting view. Never put them on the call's
// audio worklet, in a URL, in local storage or in a query cache.
export interface QueueReplay {
  text: string;
  audio: string;
}

export function parseQueueReplay(value: Partial<QueueReplay>): QueueReplay {
  const text = typeof value.text === "string" ? value.text.trim().slice(0, 500) : "";
  // Up to 8 s of 16 kHz mono PCM16 as a WAV, with room for its headers.
  const audio = typeof value.audio === "string" && value.audio.length <= 350000 ? value.audio : "";
  return { text, audio };
}

function wavBuffer(encoded: string) {
  const raw = atob(encoded);
  if (!raw.startsWith("RIFF") || raw.slice(8, 12) !== "WAVE") throw new Error("无法解码回听音频");
  const bytes = Uint8Array.from(raw, (v) => v.charCodeAt(0));
  return bytes.buffer;
}

// A player belongs to one generation and one alert. Re-check ownership
// after decoding: a takeover or call switch may have happened meanwhile.
export class QueuePlayer {
  private context?: AudioContext;
  private source?: AudioBufferSourceNode;

  async play(encoded: string, permitted: () => boolean, finished: () => void) {
    this.stop();
    if (!permitted()) return false;
    const ctx = this.context = new AudioContext();
    try {
      const [, buffer] = await Promise.all([ctx.resume(), ctx.decodeAudioData(wavBuffer(encoded))]);
      if (this.context !== ctx) return false;
      if (!permitted()) {
        this.stop();
        return false;
      }
      if (buffer.numberOfChannels !== 1 || buffer.duration > 8.05) throw new Error("回听音频格式无效");
      const node = this.source = ctx.createBufferSource();
      node.buffer = buffer;
      node.connect(ctx.destination);
      node.onended = () => {
        if (this.source !== node) return;
        this.stop();
        finished();
      };
      node.start();
      return true;
    } catch (error) {
      if (this.context !== ctx) return false;
      this.stop();
      throw error;
    }
  }

  stop() {
    if (this.source) {
      this.source.onended = null;
      this.source.stop();
      this.source.disconnect();
      this.source = undefined;
    }
    this.context?.close().catch(() => {});
    this.context = undefined;
  }
}
