import clsx from "clsx";
import { Binary, Check, Copy, ImageIcon, UserRound } from "lucide-react";
import { useState } from "react";
import type { Message } from "../lib/api";
import { categoryIcon, spamCategories } from "../lib/categories";
import { Badge, PeerAvatar } from "./ui";

// CategoryMark labels advertising and spam in a list. The other categories
// say what the message itself says already.
export function CategoryMark({ name, className }: { name: string; className?: string }) {
  if (!spamCategories.includes(name)) return null;
  return <Badge className={className}>{name}</Badge>;
}

// SenderAvatar is the sender's picture, or what kind of message it is.
export function SenderAvatar({ message, size = "md" }: { message: Pick<Message, "category" | "kind" | "binary" | "avatar">; size?: "md" | "lg" }) {
  if (message.avatar) return <PeerAvatar src={message.avatar} size={size} />;
  const Icon = message.kind === "mms" ? ImageIcon : message.binary ? Binary : message.category ? categoryIcon(message.category) : UserRound;
  return (
    <div className={clsx("flex shrink-0 items-center justify-center rounded-full bg-line text-muted", size === "lg" ? "size-12" : "size-10")}>
      <Icon className={size === "lg" ? "size-5" : "size-[18px]"} />
    </div>
  );
}

// preview flattens a body to one line for the list.
export function preview(m: Message): string {
  if (m.kind === "mms") {
    const text = mmsText(m);
    if (text) return `[彩信] ${text.replace(/\s+/g, " ").trim()}`;
    return m.body ? `[彩信] ${m.body}` : "[彩信通知]";
  }
  if (m.binary) return "[二进制数据]";
  return m.body.replace(/\s+/g, " ").trim();
}

// mmsText joins the text parts of a downloaded MMS.
export function mmsText(m: Message): string {
  return (m.mmsParts ?? [])
    .map((p) => p.text?.trim() ?? "")
    .filter(Boolean)
    .join("\n");
}

// CodePill shows the verification code with one-tap copy.
export function CodePill({ code }: { code: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <button
      type="button"
      onClick={async (e) => {
        e.stopPropagation();
        try {
          await navigator.clipboard.writeText(code);
          setCopied(true);
          setTimeout(() => setCopied(false), 1500);
        } catch {
          /* clipboard unavailable (e.g. plain HTTP on a LAN address) */
        }
      }}
      title="复制验证码"
      className="inline-flex items-center gap-1.5 rounded bg-accent/10 px-2 py-0.5 text-[13px] font-semibold tracking-wider text-accent tabular-nums transition hover:bg-accent/16"
    >
      {code}
      {copied ? <Check className="size-3.5" /> : <Copy className="size-3.5" />}
    </button>
  );
}
