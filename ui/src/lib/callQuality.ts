// How a call's voice gets through, and whose signal is bad. The gateway grades
// the way between the far end and itself, and how our voice reaches it; how the
// call's voice reaches this page only the page can tell. The iPhone app does
// the same, see HandoffKit/CallQuality.swift.

export type Level = "good" | "fair" | "poor";

export interface CallQuality {
  line?: Level; // missing while nobody knows, and on a module's own call
  side?: "home" | "peer"; // whose reception makes it bad
  gone?: boolean; // nothing has come from the far end for longer than any silence takes
  phone?: Level; // how the voice of whoever talks here gets to the gateway, if badly
}

export interface Reception {
  bars: number; // of 4
  label: string;
  note: string; // whose signal is bad, or that the far end is gone
  gone: boolean;
}

const rank = { poor: 0, fair: 1, good: 2 };
const worst = (levels: (Level | undefined)[]) => levels.filter((l) => l !== undefined).sort((a, b) => rank[a] - rank[b])[0];

// reception is what to say about a call; link is how its voice gets to this
// page, if it does, and near whose side that is.
export function reception(q: CallQuality | undefined, link: Level | undefined, near: string): Reception | null {
  if (q?.gone) {
    const why = q.side === "home" ? "家里网关信号很差" : q.side === "peer" ? "对方可能已断线" : "电话可能已断";
    return { bars: 0, label: "没有通话信号", note: `听不到对方了，${why}`, gone: true };
  }
  const bad: { who: string; level: Level }[] = [];
  const ours = worst([link, q?.phone]);
  if (ours && ours !== "good") bad.push({ who: near, level: ours });
  if (q?.line && q.line !== "good") bad.push({ who: q.side === "home" ? "家里网关" : q.side === "peer" ? "对方" : "线路", level: q.line });
  const level = worst([...bad.map((b) => b.level), q?.line]);
  if (!level) return null; // a good way to here says nothing about the rest
  const note = bad.length > 1 ? `${bad.map((b) => b.who).join("和")}信号都不好` : bad.length ? bad[0].who + (level === "poor" ? "信号很差" : "信号不稳") : "";
  return { bars: { poor: 1, fair: 2, good: 4 }[level], label: { poor: "通话信号很差", fair: "通话信号不稳", good: "通话信号良好" }[level], note, gone: false };
}

// ArrivalMeter grades how the voice gets here. It comes over TCP, so nothing is
// ever lost: it stops, and then comes all at once, too late to be played. The
// rules are those of the gateway, see internal/agent/quality. Times are in ms.
export class ArrivalMeter {
  private grade: Level | undefined;
  private seconds: { due: number; missing: number }[] = [];
  private current = { due: 0, missing: 0 };
  private began = -1;
  private last = -1;
  private worse = 0;
  private better = 0;

  frame(now: number) {
    const gap = this.last < 0 ? 0 : now - this.last;
    this.last = now;
    if (gap > 200) {
      const missing = Math.floor((gap - 100) / 20); // the player has a little in store
      this.current.due += missing;
      this.current.missing += missing;
    }
    this.current.due++;
    if (this.began < 0) this.began = now;
    if (now - this.began < 1000) return;
    this.began = now;
    this.seconds = [...this.seconds, this.current].slice(-5);
    this.current = { due: 0, missing: 0 };
    this.judge();
  }

  level(now: number): Level | undefined {
    return this.last >= 0 && now - this.last > 3000 ? "poor" : this.grade;
  }

  private judge() {
    // One bad moment does not show: the worst second is left out, though no more
    // than a second of voice.
    const most = this.seconds.reduce((a, b) => (b.missing > a.missing ? b : a));
    const over = Math.max(0, most.missing - 50);
    const due = this.seconds.reduce((n, s) => n + s.due, over - most.due);
    if (due <= 0) return;
    const share = this.seconds.reduce((n, s) => n + s.missing, over - most.missing) / due;
    const was = this.grade;
    const poor = was === "poor" ? share > 0.05 : share >= 0.08;
    const fair = was === "poor" || was === "fair" ? share > 0.01 : share >= 0.03;
    const next = poor ? "poor" : fair ? "fair" : "good";
    if (!was) {
      if (next === "good" || this.seconds.length === 5) this.grade = next;
      return;
    }
    this.worse = rank[next] < rank[was] ? this.worse + 1 : 0;
    this.better = rank[next] > rank[was] ? this.better + 1 : 0;
    if (this.worse >= 2 || this.better >= 10) {
      this.grade = next;
      this.worse = this.better = 0;
    }
  }
}
