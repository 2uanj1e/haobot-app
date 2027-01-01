import { useState, type FormEvent } from "react";
import { api, ApiError } from "../lib/api";
import { Brand } from "../components/Layout";
import { Button, Input } from "../components/ui";

export function Login({ onLogin }: { onLogin: () => void }) {
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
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
        <label htmlFor="password" className="mt-8 mb-1.5 block text-[13px] font-medium">
          管理员密码
        </label>
        <Input id="password" type="password" autoComplete="current-password" autoFocus value={password} onChange={(e) => setPassword(e.target.value)} className="h-11" />
        {error && <p className="mt-1.5 text-[13px] text-bad">{error}</p>}
        <Button type="submit" variant="primary" size="lg" className="mt-3 w-full" loading={busy} disabled={!password}>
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
