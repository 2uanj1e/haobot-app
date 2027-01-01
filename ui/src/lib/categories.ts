import { BadgeDollarSign, Bell, KeyRound, Megaphone, PhoneOff, RadioTower, Shapes, Truck, UserRound, type LucideIcon } from "lucide-react";

const icons: Record<string, LucideIcon> = {
  验证码: KeyRound,
  账单交易: BadgeDollarSign,
  快递物流: Truck,
  营销推广: Megaphone,
  推销骚扰: PhoneOff,
  运营商: RadioTower,
  通知提醒: Bell,
  个人消息: UserRound,
};

export function categoryIcon(name: string): LucideIcon {
  return icons[name] ?? Shapes;
}

// spamCategories are what /api/activity counts as spam, and the only ones a
// list marks: the others are what one expects of a message.
export const spamCategories = ["营销推广", "推销骚扰"];

// sourceLabel says who chose a message's category.
export const sourceLabel: Record<string, string> = { rule: "按固定规则", llm: "AI 分的", manual: "手动改的" };
