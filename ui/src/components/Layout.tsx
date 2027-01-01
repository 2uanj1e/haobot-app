import clsx from "clsx";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { BookUser, CardSim, Ellipsis, LayoutDashboard, MessageSquareText, Phone, ScrollText, Settings } from "lucide-react";
import { Link, NavLink, NavigationType, Outlet, useLocation, useNavigationType } from "react-router-dom";
import { useOutdated, useStatus } from "../lib/hooks";
import { ago } from "../lib/format";
import { pageTitle } from "../lib/pageTitle";
import { useLasting } from "../lib/useLasting";
import { deviceHealth, knownDevices } from "../lib/devices";
import { Count, Dot } from "./ui";
import { CallCenter } from "./CallCenter";
import { ErrorBoundary } from "./ErrorBoundary";
import { Popover } from "./Popover";

const nav = [
  { to: "/", label: "首页", icon: LayoutDashboard, end: true },
  { to: "/messages", label: "短信", icon: MessageSquareText },
  { to: "/calls", label: "通话", icon: Phone },
  { to: "/contacts", label: "通讯录", icon: BookUser, seldom: true },
  { to: "/device", label: "SIM 卡", icon: CardSim },
  { to: "/settings", label: "设置", icon: Settings, seldom: true },
  { to: "/logs", label: "日志", icon: ScrollText, seldom: true },
];

export function Layout({ live }: { live: boolean }) {
  const { data: status, dataUpdatedAt } = useStatus();
  const outdated = useOutdated();
  const { pathname } = useLocation();
  const moved = useNavigationType();
  const stale = useLasting(!live, 8000);
  const badge = (to: string) => (to === "/messages" ? (status?.messages.unread ?? 0) : to === "/calls" ? (status?.missedCalls ?? 0) : 0);

  useEffect(() => {
    document.title = pageTitle(pathname);
    return () => {
      document.title = pageTitle("/");
    };
  }, [pathname]);

  // A page opens at its top; going back, the browser finds the old place.
  useLayoutEffect(() => {
    if (moved !== NavigationType.Pop) window.scrollTo(0, 0);
  }, [pathname]); // eslint-disable-line react-hooks/exhaustive-deps

  // The overview says at length what is wrong; the device page is where it is
  // mended. With nothing read yet, both say themselves what is out of reach.
  const speaks = pathname === "/" || pathname === "/device";
  const trouble = status && !speaks ? knownDevices(status).filter((d) => d.enabled && deviceHealth(d).tone !== "ok") : [];
  const none = status && !speaks && !knownDevices(status).some((d) => d.enabled);
  const offline = stale && (!!status || !speaks);

  return (
    <div className="flex min-h-full">
      {/* Sidebar (desktop) */}
      <aside className="sticky top-0 hidden h-screen w-52 shrink-0 flex-col border-r border-line px-3 py-5 lg:flex">
        <div className="px-3">
          <Brand />
        </div>
        <nav className="mt-7 flex flex-col gap-0.5">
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
      </aside>

      <div className="flex min-w-0 flex-1 flex-col">
        {/* Top bar (mobile) */}
        <header className="sticky top-0 z-30 flex h-12 items-center border-b border-line bg-bg px-4 lg:hidden">
          <Brand />
        </header>

        <main className="mx-auto w-full max-w-6xl flex-1 px-4 pt-5 pb-[calc(7rem+var(--call-bar,0px))] sm:px-8 lg:pt-8 lg:pb-[calc(3rem+var(--call-bar,0px))]">
          {(trouble.length > 0 || none || offline) && (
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
              {offline &&
                (outdated ? (
                  <span className="flex items-center gap-1.5 font-medium">
                    <Dot tone="bad" />
                    连不上号码托管{status && `，下面是${ago(new Date(dataUpdatedAt).toISOString())}的内容`}
                  </span>
                ) : (
                  <span className="text-muted">正在重连，来电和短信会晚一点显示</span>
                ))}
            </div>
          )}
          <ErrorBoundary key={pathname}>
            <Outlet />
          </ErrorBoundary>
        </main>
      </div>

      <CallCenter liveUpdates={live} />

      {/* Bottom nav (mobile) */}
      <nav className="fixed inset-x-0 bottom-0 z-40 border-t border-line bg-panel pb-[env(safe-area-inset-bottom)] lg:hidden">
        <div className="mx-auto flex max-w-lg justify-around px-2">
          {nav.map(
            (item) =>
              !item.seldom && (
                <NavLink key={item.to} to={item.to} end={item.end} className={({ isActive }) => tabClass(isActive)}>
                  <item.icon className="size-5" />
                  {item.label}
                  {badge(item.to) > 0 && <Count n={badge(item.to)} tone={item.to === "/calls" ? "bad" : "info"} className="absolute top-1 left-1/2 ml-1.5" />}
                </NavLink>
              ),
          )}
          <MoreTab />
        </div>
      </nav>
    </div>
  );
}

const tabClass = (active: boolean) => clsx("relative flex flex-1 flex-col items-center gap-1 py-2 text-[11px] font-medium", active ? "text-accent" : "text-muted");

// MoreTab holds the pages that are seldom opened, as a phone's tab bar does.
function MoreTab() {
  const { pathname } = useLocation();
  const anchor = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const pages = nav.filter((item) => item.seldom);
  return (
    <>
      <button ref={anchor} type="button" aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(!open)} className={tabClass(pages.some((item) => pathname.startsWith(item.to)))}>
        <Ellipsis className="size-5" />
        更多
      </button>
      <Popover anchor={anchor} open={open} onClose={() => setOpen(false)} width={168} align="end">
        {pages.map((item) => (
          <NavLink
            key={item.to}
            to={item.to}
            role="menuitem"
            onClick={() => setOpen(false)}
            className={({ isActive }) => clsx("flex h-11 items-center gap-3 rounded-md px-3 text-[15px] hover:bg-panel-2", isActive && "font-medium text-accent")}
          >
            <item.icon className="size-[18px]" />
            {item.label}
          </NavLink>
        ))}
      </Popover>
    </>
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
      <span className={clsx("font-semibold tracking-tight", large ? "text-2xl" : "text-[17px]")}>号码托管</span>
    </div>
  );
}
