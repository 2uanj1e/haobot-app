const names: Record<string, string> = {
  messages: "短信",
  calls: "通话",
  contacts: "通讯录",
  device: "SIM 卡",
  settings: "设置",
  logs: "日志",
};

// pageTitle is the browser tab's title for a path.
export function pageTitle(pathname: string): string {
  const name = names[pathname.split("/")[1]];
  return name ? `${name} - 号码托管` : "号码托管";
}
