import clsx from "clsx";
import { useState, type FormEvent } from "react";
import { api, ApiError } from "../lib/api";
import { Brand } from "../components/Layout";
import { Button, Input } from "../components/ui";

export function Login({ expired, onLogin }: { expired?: boolean; onLogin: () => void }) {
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  // The password is read from the form: a browser fills it in without a change
  // event, so a button that waits for one would stay grey.
  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const password = String(new FormData(e.currentTarget).get("password") ?? "");
    if (!password) return document.getElementById("password")?.focus();
    setBusy(true);
    setError("");
    try {
      await api.post("/api/login", { password });
      onLogin();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "登录失败");
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="flex min-h-full items-center justify-center px-6 py-12">
      <form onSubmit={submit} className="w-full max-w-xs">
        <Brand large />
        {expired && (
          <p role="status" className="mt-6 text-[13px] text-warn">
            登录失效了，请重新输入密码
          </p>
        )}
        <label htmlFor="password" className={clsx("mb-1.5 block text-[13px] font-medium", expired ? "mt-3" : "mt-8")}>
          密码
        </label>
        <Input id="password" name="password" type="password" autoComplete="current-password" autoFocus className="h-11" />
        {error && (
          <p role="alert" className="mt-1.5 text-[13px] text-bad">
            {error}
          </p>
        )}
        <Button type="submit" variant="primary" size="lg" className="mt-3 w-full" loading={busy}>
          登录
        </Button>
        <details className="mt-6 text-[13px] text-muted">
          <summary className="cursor-pointer text-accent">不知道密码？</summary>
          <p className="mt-2 leading-relaxed">
            第一次启动时，随机密码写在终端或日志里。忘记了就在服务器上执行 <code className="font-mono text-fg">haobot-agent passwd</code> 重设。
          </p>
        </details>
      </form>
    </div>
  );
}
