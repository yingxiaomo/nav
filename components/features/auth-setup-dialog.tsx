"use client";

import { useState, useEffect } from "react";
import { Loader2, Lock, Eye, EyeOff, KeyRound } from "lucide-react";
import { request, apiWrite } from "@/lib/utils/api";

interface Props {
  baseUrl: string;
}

export function AuthSetupDialog({ baseUrl }: Props) {
  const [state, setState] = useState<'loading' | 'uninitialized' | 'ready'>('loading');
  const [username, setUsername] = useState('');
  const [bootstrapSecret, setBootstrapSecret] = useState('');
  const [password, setPassword] = useState('');
  const [confirm, setConfirm] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [showPw, setShowPw] = useState(false);

  useEffect(() => {
    request<{ setupRequired?: boolean }>(baseUrl, "/api/v1/auth/status")
      .then(d => setState(d.ok && d.data.setupRequired ? 'uninitialized' : 'ready'))
      .catch(() => setState('ready'));
  }, [baseUrl]);

  const handleSetup = async () => {
    if (busy) return;
    if (!bootstrapSecret) { setError('请输入服务端配置的初始化密钥'); return; }
    if (username.trim().length < 2) { setError('用户名至少 2 个字符'); return; }
    if (password.length < 6) { setError('密码至少 6 位'); return; }
    if (password !== confirm) { setError('两次密码不一致'); return; }
    setBusy(true);
    setError('');
    try {
      // 1. 设置管理员账号（后端 setup 成功即自动签发会话，无需再单独登录）
      const sr = await request<{ error?: string; message?: string }>(baseUrl, '/api/v1/auth/setup', {
        method: 'POST', body: { username: username.trim(), password, bootstrapSecret },
      });
      if (!sr.ok) {
        // 错误体为 {error: 英文状态文本, message: 中文说明}，优先展示中文说明
        setError(sr.data?.message || sr.data?.error || '设置失败');
        setBusy(false);
        return;
      }
      // 2. 把前端数据同步到后端（避免刷新后红点）。PUT 只 upsert、不带 deleted*Ids，
      // 不会删除后端数据；账号已建好，本地数据损坏也不能卡在弹窗里
      try {
        const localRaw = localStorage.getItem('clean-nav-local-data');
        if (localRaw) {
          const body = JSON.parse(localRaw);
          const snapshot = await request(baseUrl, '/api/v1/data');
          const etag = snapshot.ok && snapshot.headers?.get('ETag');
          if (etag) await apiWrite(baseUrl, '/api/v1/data', { method: 'PUT', headers: { 'If-Match': etag }, body });
        }
      } catch { /* 本地数据不可用则跳过同步 */ }

      // 3. 刷新页面
      window.location.reload();
    } catch {
      setError('网络错误，请检查后端是否已启动');
      setBusy(false);
    }
  };

  if (state !== 'uninitialized') return null;

  return (
    <div className="fixed inset-0 z-[100] flex items-center justify-center bg-black/60 backdrop-blur-sm">
      <div className="bg-background/95 backdrop-blur-xl border border-border/40 rounded-2xl p-6 w-80 shadow-2xl">
        <div className="flex flex-col items-center mb-4">
          <div className="w-12 h-12 rounded-full bg-primary/10 flex items-center justify-center mb-3">
            <KeyRound className="size-6 text-primary" />
          </div>
          <h2 className="text-base font-semibold text-foreground">初始化管理员密码</h2>
          <p className="text-xs text-muted-foreground/70 mt-1 text-center">
            首次使用需要设置管理员密码
          </p>
        </div>

        <div className="space-y-2.5">
          <input
            type="password"
            value={bootstrapSecret}
            onChange={e => setBootstrapSecret(e.target.value)}
            placeholder="服务端配置的初始化密钥"
            aria-label="初始化密钥"
            autoComplete="off"
            className="w-full px-3 py-2 rounded-xl text-sm bg-muted/50 border border-border/40 text-foreground placeholder:text-muted-foreground/40 outline-none focus:border-border/80 transition-colors"
            onKeyDown={e => e.key === 'Enter' && handleSetup()}
          />
          <input
            type="text"
            value={username}
            onChange={e => setUsername(e.target.value)}
            placeholder="用户名（至少 2 个字符）"
            autoComplete="username"
            className="w-full px-3 py-2 rounded-xl text-sm bg-muted/50 border border-border/40 text-foreground placeholder:text-muted-foreground/40 outline-none focus:border-border/80 transition-colors"
            onKeyDown={e => e.key === 'Enter' && handleSetup()}
          />
          <div className="relative">
            <input
              type={showPw ? 'text' : 'password'}
              value={password}
              onChange={e => setPassword(e.target.value)}
              placeholder="设置密码（至少 6 位）"
              className="w-full px-3 py-2 rounded-xl text-sm bg-muted/50 border border-border/40 text-foreground placeholder:text-muted-foreground/40 outline-none focus:border-border/80 transition-colors pr-9"
              onKeyDown={e => e.key === 'Enter' && handleSetup()}
            />
            <button
              type="button"
              className="absolute right-2.5 top-1/2 -translate-y-1/2 text-muted-foreground/60 hover:text-foreground"
              onClick={() => setShowPw(!showPw)}
            >
              {showPw ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
            </button>
          </div>
          <input
            type={showPw ? 'text' : 'password'}
            value={confirm}
            onChange={e => setConfirm(e.target.value)}
            placeholder="确认密码"
            className="w-full px-3 py-2 rounded-xl text-sm bg-muted/50 border border-border/40 text-foreground placeholder:text-muted-foreground/40 outline-none focus:border-border/80 transition-colors"
            onKeyDown={e => e.key === 'Enter' && handleSetup()}
          />
          {error && (
            <div className="p-2 rounded-lg text-xs bg-destructive/10 border border-destructive/25 text-destructive">
              {error}
            </div>
          )}
          <button
            className="w-full py-2 rounded-xl text-sm font-medium text-white transition-colors disabled:opacity-50 flex items-center justify-center gap-1.5"
            style={{ background: '#6366f1' }}
            disabled={busy || !bootstrapSecret || !username || !password || !confirm}
            onClick={handleSetup}
          >
            {busy ? <><Loader2 className="size-4 animate-spin" /> 初始化中...</> : <><Lock className="size-4" /> 初始化并登录</>}
          </button>
        </div>
      </div>
    </div>
  );
}
