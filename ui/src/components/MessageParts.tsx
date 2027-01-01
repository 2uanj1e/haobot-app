import { Binary, Check, Copy, ImageIcon } from "lucide-react";
import { useState } from "react";
import type { Conversation, Message } from "../lib/api";
import { categoryIcon, spamCategories } from "../lib/categories";
import { copyFailed, copyText } from "../lib/copyText";
import { phoneNumber } from "../lib/format";
import { isPersonalNumber } from "../lib/sms";
import { Badge, NameAvatar, useToast } from "./ui";

// CategoryMark labels advertising and spam in a list. The other categories
// say what the message itself says already.
export function CategoryMark({ name, className }: { name: string; className?: string }) {
  if (!spamCategories.includes(name)) return null;
  return <Badge className={className}>{name}</Badge>;
}

// SenderAvatar is a person's photo or letter, whatever the last message was. A
// service number without a logo shows what kind of message it sent.
export function SenderAvatar({ c }: { c: Conversation }) {
  if (c.avatar || c.nameSource === "contact" || isPersonalNumber(c.peer)) return <NameAvatar src={c.avatar} name={c.name} />;
  const Icon = c.last.kind === "mms" ? ImageIcon : c.last.binary ? Binary : categoryIcon(c.last.category);
  return (
    <span className="flex size-10 shrink-0 items-center justify-center rounded-full bg-line text-muted">
      <Icon className="size-[18px]" />
    </span>
  );
}

// displayPeer is who a conversation is with: the name, else the number.
export function displayPeer(c: Conversation): string {
  return c.name || phoneNumber(c.last.direction === "in" ? c.last.sender || c.peer : c.peer);
}

// preview flattens a body to one line for the list.
export function preview(m: Message): string {
  if (m.kind === "mms") {
    const text = mmsText(m);
    if (text) return `[彩信] ${text.replace(/\s+/g, " ").trim()}`;
    return m.body ? `[彩信] ${m.body}` : "[彩信通知]";
  }
  if (m.binary) return "这条内容显示不了";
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
  const toast = useToast();
  return (
    <button
      type="button"
      onClick={async (e) => {
        e.stopPropagation();
        try {
          await copyText(code);
          setCopied(true);
          setTimeout(() => setCopied(false), 1500);
        } catch {
          toast.error(copyFailed);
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
