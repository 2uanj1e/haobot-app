// recordingLength is how long a call's recording lasts, in seconds, from the
// 44 bytes before its sound. preload="metadata" would show it too, but Chrome
// then takes about 4 MB of every recording on the page and holds on to the
// connections, so nothing else loads.
export async function recordingLength(id: number): Promise<number> {
  const stop = new AbortController();
  const res = await fetch(`/api/calls/${id}/recording`, { headers: { Range: "bytes=0-43" }, signal: stop.signal });
  if (res.status !== 206) {
    stop.abort(); // the whole file, or an error
    throw new Error("没有取到录音的开头");
  }
  const head = await res.arrayBuffer();
  const text = (at: number) => String.fromCharCode(...new Uint8Array(head, at, 4));
  if (head.byteLength !== 44 || text(0) !== "RIFF" || text(8) !== "WAVE" || text(36) !== "data") throw new Error("录音文件的开头不对");
  const view = new DataView(head);
  return view.getUint32(40, true) / view.getUint32(28, true);
}

// playTime writes seconds as a player does: 2:05, 1:02:05.
export function playTime(seconds: number): string {
  const s = Math.floor(seconds);
  const two = (n: number) => String(n).padStart(2, "0");
  const minutes = Math.floor(s / 60) % 60;
  return s >= 3600 ? `${Math.floor(s / 3600)}:${two(minutes)}:${two(s % 60)}` : `${minutes}:${two(s % 60)}`;
}
