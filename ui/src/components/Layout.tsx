import clsx from "clsx";
import { BookUser, CardSim, LayoutDashboard, LogOut, MessageSquareText, Monitor, Moon, Phone, ScrollText, Settings, Sun } from "lucide-react";
import { Link, NavLink, Outlet, useLocation } from "react-router-dom";
import { useQueryClient } from "@tanstack/react-query";
import { api } from "../lib/api";
import { useStatus } from "../lib/hooks";
import { useLasting } from "../lib/useLasting";
import { usePrefs, type Theme } from "../lib/prefs";
import { deviceHealth, knownDevices } from "../lib/devices";
import { Count, Dot, IconButton, Segmented } from "./ui";
import { CallCenter } from "./CallCenter";

const nav = [
  { to: "/", label: "概览", icon: LayoutDashboard, end: true },
  { to: "/messages", label: "短信", icon: MessageSquareText },
  { to: "/calls", label: "电话", icon: Phone },
  { to: "/contacts", label: "通讯录", icon: BookUser },
  { to: "/device", label: "设备", icon: CardSim },
  { to: "/settings", label: "设置", icon: Settings },
  { to: "/logs", label: "日志", icon: ScrollText },
];

const themeIcon: Record<Theme, typeof Sun> = { system: Monitor, dark: Moon, light: Sun };
const themeNext: Record<Theme, Theme> = { system: "dark", dark: "light", light: "system" };
const themeLabel: Record<Theme, string> = { system: "跟随系统", dark: "深色", light: "浅色" };

export function Layout({ live }: { live: boolean }) {
  const { data: status } = useStatus();
  const { mode, setMode, theme, setTheme } = usePrefs();
  const qc = useQueryClient();
  const { pathname } = useLocation();
  const stale = useLasting(!live, 8000);
  const badge = (to: string) => (to === "/messages" ? (status?.messages.unread ?? 0) : to === "/calls" ? (status?.missedCalls ?? 0) : 0);

  const logout = async () => {
    await api.post("/api/logout").catch(() => {});
    qc.clear();
    window.location.assign("/");
  };

  const ThemeIcon = themeIcon[theme];
  // The overview says at length what is wrong; the device page is where it is mended.
  const trouble = status && pathname !== "/" && pathname !== "/device" ? knownDevices(status).filter((d) => d.enabled && deviceHealth(d).tone !== "ok") : [];
  const none = status && pathname !== "/" && pathname !== "/device" && !knownDevices(status).some((d) => d.enabled);

  const modes = (
    <Segmented
      size="sm"
      label="界面模式"
      value={mode}
      onChange={setMode}
      options={[
        { value: "simple", label: "简洁", title: "简洁：只有常用功能" },
        { value: "pro", label: "专业", title: "专业：多出 AT 控制台、射频参数和原始数据" },
      ]}
    />
  );

  return (
    <div className="flex min-h-full">
      {/* Sidebar (desktop) */}
      <aside className="sticky top-0 hidden h-screen w-52 shrink-0 flex-col border-r border-line px-3 py-5 lg:flex">
        <div className="px-3">
          <Brand />
        </div>
        <nav className="mt-7 flex flex-1 flex-col gap-0.5">
          {nav.map((item) => (
            <NavLink
              key={item.to}
              to={item.to}
              end={item.end}
              className={({ isActive }) => clsx("flex h-10 items-center gap-3 rounded-md px-3 text-[15px] transition", isActive ? "bg-accent/10 font-medium text-accent" : "text-fg hover:bg-line")}
            >
              <item.icon className="size-[18px]" />
              <span className="flex-1">{item.label}</span>
              {badge(item.to) > 0 && <Count n={badge(item.to)} tone={item.to === "/calls" ? "bad" : "info"} />}
            </NavLink>
          ))}
        </nav>
        <div className="space-y-3 px-3">
          {modes}
          <div className="flex items-center justify-between">
            <Segmented
              size="sm"
              label="主题"
              value={theme}
              onChange={setTheme}
              options={(["system", "light", "dark"] as const).map((t) => {
                const Icon = themeIcon[t];
                return { value: t, label: <Icon className="size-4" />, title: themeLabel[t] };
              })}
            />
            <IconButton icon={LogOut} label="退出登录" onClick={logout} className="-mr-2" />
          </div>
        </div>
      </aside>

      <div className="flex min-w-0 flex-1 flex-col">
        {/* Top bar (mobile) */}
        <header className="sticky top-0 z-30 flex h-12 items-center gap-1 border-b border-line bg-bg px-4 lg:hidden">
          <div className="flex-1">
            <Brand />
          </div>
          {modes}
          <IconButton icon={ThemeIcon} label={`主题：${themeLabel[theme]}`} onClick={() => setTheme(themeNext[theme])} />
          <IconButton icon={LogOut} label="退出登录" onClick={logout} className="-mr-2" />
        </header>

        <main className="mx-auto w-full max-w-6xl flex-1 px-4 pt-5 pb-28 sm:px-8 lg:pt-8 lg:pb-12">
          {(trouble.length > 0 || none || stale) && (
            <div className="mb-4 flex flex-wrap items-center gap-x-5 gap-y-1 text-[13px]">
              {trouble.map((d) => (
                <Link key={d.id} to={`/device?d=${encodeURIComponent(d.id)}`} className="flex items-center gap-1.5 font-medium hover:underline">
                  <Dot tone={deviceHealth(d).tone} />
                  {d.name}：{deviceHealth(d).label}
                </Link>
              ))}
              {none && (
                <Link to="/device" className="flex items-center gap-1.5 font-medium hover:underline">
                  <Dot tone="bad" />
                  没有可用的 SIM 卡
                </Link>
              )}
              {stale && <span className="text-muted">实时更新断开了，现在每 30 秒刷新一次</span>}
            </div>
          )}
          <Outlet />
        </main>
      </div>

      <CallCenter liveUpdates={live} />

      {/* Bottom nav (mobile) */}
      <nav className="fixed inset-x-0 bottom-0 z-40 border-t border-line bg-panel pb-[env(safe-area-inset-bottom)] lg:hidden">
        <div className="mx-auto flex max-w-lg justify-around px-2">
          {nav.map((item) => (
            <NavLink
              key={item.to}
              to={item.to}
              end={item.end}
              className={({ isActive }) => clsx("relative flex flex-1 flex-col items-center gap-1 py-2 text-[11px] font-medium", isActive ? "text-accent" : "text-muted")}
            >
              <item.icon className="size-5" />
              {item.label}
              {badge(item.to) > 0 && <Count n={badge(item.to)} tone={item.to === "/calls" ? "bad" : "info"} className="absolute top-1 left-1/2 ml-1.5 min-w-4 px-1 text-[10px] leading-4" />}
            </NavLink>
          ))}
        </div>
      </nav>
    </div>
  );
}

// Brand is the app's icon, a SIM card with a handset on it, and its name.
export function Brand({ large }: { large?: boolean }) {
  return (
    <div className={clsx("flex items-center", large ? "gap-3" : "gap-2")}>
      <svg viewBox="8 2 50 60" className={large ? "h-10" : "h-6"} aria-hidden>
        <path className="fill-accent-fill" d="M16 4h23.5a6 6 0 0 1 4.2 1.8l10.6 10.6a6 6 0 0 1 1.7 4.2V54a6 6 0 0 1-6 6H16a6 6 0 0 1-6-6V10a6 6 0 0 1 6-6z" />
        <path fill="#fff" transform="translate(16.5 18.5) scale(1.35)" d="M6.6 2.3c.8 0 1.5.5 1.7 1.3l.9 3.2c.2.7 0 1.4-.6 1.9L7.3 9.7a12.5 12.5 0 0 0 7 7l1-1.3c.5-.6 1.2-.8 1.9-.6l3.2.9c.8.2 1.3.9 1.3 1.7V20c0 1-.8 1.8-1.8 1.8C10 21.8 2.2 14 2.2 4.1c0-1 .8-1.8 1.8-1.8z" />
      </svg>
      <span className={clsx("font-semibold tracking-tight", large ? "text-2xl" : "text-[17px]")}>号小助</span>
    </div>
  );
}
