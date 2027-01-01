import clsx from "clsx";
import type { TranscriptLine } from "../lib/api";

// Transcript shows a call as the conversation it was: the caller on the left,
// the assistant answering on the right.
export function Transcript({ lines }: { lines: TranscriptLine[] }) {
  return (
    <ol className="space-y-1">
      {lines.map((l, i) => {
        const caller = l.role === "caller";
        return (
          <li key={i} className={clsx("flex", caller ? "justify-start pr-10" : "justify-end pl-10", i > 0 && lines[i - 1].role !== l.role && "pt-1")}>
            <p className={clsx("rounded-lg px-3 py-1.5 text-[13px] leading-relaxed", caller ? "bg-line" : "bg-accent/12", l.final === false && "opacity-60")}>
              <span className="sr-only">{caller ? "对方：" : "AI："}</span>
              {l.text}
            </p>
          </li>
        );
      })}
    </ol>
  );
}
