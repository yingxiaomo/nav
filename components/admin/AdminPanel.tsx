'use client';

import { useState, useEffect, useRef } from 'react';
import Link from 'next/link';
import {
  Settings, LogOut, Lock, Key, ShieldAlert, Eye, EyeOff,
  Loader2, AlertTriangle,
} from 'lucide-react';
import { Button } from '@/components/ui/button';
import { ConfirmDialog } from '@/components/ui/confirm-dialog';
import { Toaster } from '@/components/ui/sonner';
import { toast } from 'sonner';
import { clearSensitiveLocalData } from "@/lib/utils/local-cleanup";
import { req, API, StatusInfo, ConfirmState, TABS, TabId, Spinner } from './admin-tabs';

// ── Lazy-loaded tab components ──
import OverviewTab from './tabs/overview-tab';
import CategoriesTab from './tabs/categories-tab';
import BookmarksTab from './tabs/bookmarks-tab';
import TodosTab from './tabs/todos-tab';
import NotesTab from './tabs/notes-tab';
import MonitorTab from './tabs/monitor-tab';
import DockerTab from './tabs/docker-tab';
import BackupTab from './tabs/backup-tab';
import SettingsTab from './tabs/settings-tab';
import LogsTab from './tabs/logs-tab';
import GalleryTab from './tabs/gallery-tab';

// ═══════════════════════════════════════════════════
//   MAIN COMPONENT
// ═══════════════════════════════════════════════════

export default function AdminPanel() {
  const [status, setStatus] = useState<StatusInfo | null>(null);
  const [tab, setTab] = useState<TabId>('overview');
  const [loading, setLoading] = useState(true);
  const [confirm, setConfirm] = useState<ConfirmState>({
    open: false, title: '', description: '', onConfirm: () => {},
  });

  const showConfirm = (opts: Omit<ConfirmState, 'open'>) => {
    setConfirm({ ...opts, open: true });
  };
  const closeConfirm = () => setConfirm((prev) => ({ ...prev, open: false }));

  useEffect(() => {
    (async () => {
      const { data } = await req<StatusInfo>('GET', `${API}/auth/status`);
      setStatus(data);
      setLoading(false);
    })();
  }, []);

  if (loading) return <div className="bg-card border border-border rounded-xl p-3 sm:p-6 w-[420px] max-w-[94vw] mx-auto mt-20 shadow-xl"><Spinner /></div>;
  if (status?.setupRequired) return <SetupScreen />;
  if (!status?.loggedIn) return <LoginScreen />;

  return (
    <div className="bg-card border border-border rounded-xl p-6 w-full sm:w-[960px] max-w-[100vw] sm:max-w-[94vw] mx-auto my-10 shadow-xl">
      <div className="flex justify-between items-center mb-3">
        <h1 className="flex items-center gap-1.5 m-0 text-[1.375rem] font-bold text-card-foreground tracking-tight">
          <Settings className="size-5" />
          <span>Nav Server</span>
          <Link href="/" className="ml-3 text-xs text-muted-foreground hover:text-foreground transition-colors no-underline inline-flex items-center gap-1">
            ← 返回主页
          </Link>
        </h1>
        <Button variant="outline" size="sm" onClick={doLogout}>
          <LogOut className="size-3.5" />
          退出
        </Button>
      </div>

      <div className="flex gap-1.5 bg-muted rounded-lg p-1.5 mb-6 overflow-x-auto [&::-webkit-scrollbar]:hidden snap-x snap-mandatory">
        {TABS.map((t) => (
          <Button
            key={t.id}
            variant={t.id === tab ? 'default' : 'ghost'}
            size="sm"
            onClick={() => setTab(t.id)}
            className="snap-start shrink-0 whitespace-nowrap"
          >
            {t.icon}
            {t.label}
          </Button>
        ))}
      </div>

      <div>
        <TabContent tab={tab} showConfirm={showConfirm} />
      </div>

      <ConfirmDialog
        open={confirm.open}
        onOpenChange={() => closeConfirm()}
        title={confirm.title}
        description={confirm.description}
        confirmText={confirm.confirmText}
        variant={confirm.variant}
        loading={confirm.loading}
        // onConfirm 多为异步写操作，兜住异常并提示，避免未处理的 rejection 静默吞掉失败
        onConfirm={() => { Promise.resolve(confirm.onConfirm()).catch(() => toast.error('操作失败，请重试')); closeConfirm(); }}
      />
      {/* 后台各 tab 的 toast 提示依赖此挂载点（首页的 Toaster 在 home-client，不覆盖 /admin） */}
      <Toaster position="top-center" />
    </div>
  );
}

// ══════ Tab Content Router ══════

function TabContent({ tab, showConfirm }: { tab: TabId; showConfirm: (opts: Omit<ConfirmState, 'open'>) => void }) {
  switch (tab) {
    case 'overview': return <OverviewTab />;
    case 'cats': return <CategoriesTab showConfirm={showConfirm} />;
    case 'bms': return <BookmarksTab showConfirm={showConfirm} />;
    case 'todos': return <TodosTab />;
    case 'notes': return <NotesTab showConfirm={showConfirm} />;
    case 'monitor': return <MonitorTab showConfirm={showConfirm} />;
    case 'docker': return <DockerTab />;
    case 'backup': return <BackupTab showConfirm={showConfirm} />;
    case 'settings': return <SettingsTab />;
    case 'logs': return <LogsTab />;
    case 'gallery': return <GalleryTab showConfirm={showConfirm} />;
  }
}

// ══════ Auth Screens ══════

function SetupScreen() {
  const [username, setUsername] = useState('');
  const [bootstrapSecret, setBootstrapSecret] = useState('');
  const [pw1, setPw1] = useState('');
  const [pw2, setPw2] = useState('');
  const [msg, setMsg] = useState('');
  const [busy, setBusy] = useState(false);
  const [showPw, setShowPw] = useState(false);
  const pw1Ref = useRef<HTMLInputElement>(null);
  const pw2Ref = useRef<HTMLInputElement>(null);

  const handleSubmit = async (e?: React.FormEvent) => {
    e?.preventDefault();
    if (busy) return;
    if (!bootstrapSecret) { setMsg('请输入服务端配置的初始化密钥'); return; }
    if (username.length < 2) { setMsg('用户名至少需要 2 个字符'); return; }
    if (pw1.length < 6) { setMsg('密码至少需要 6 位字符'); return; }
    if (pw1 !== pw2) { setMsg('两次输入的密码不一致'); return; }
    setBusy(true); setMsg('');
    const { ok, data } = await req<{ message?: string; error?: string }>('POST', `${API}/auth/setup`, { username, password: pw1, bootstrapSecret });
    if (ok) location.reload();
    else { setBusy(false); setMsg(data?.message || data?.error || '配置失败'); }
  };

  return (
    <div className="setup-wrapper">
      <div className="card card-narrow auth-card">
        <div className="auth-header">
          <div className="auth-icon"><Lock className="icon-lg" /></div>
          <h1>初始化管理员账号</h1>
          <p className="auth-subtitle">首次使用，请创建管理员账号以保护你的数据。</p>
        </div>

        <form onSubmit={handleSubmit}>
          <div className="setup-field">
            <label htmlFor="setup-bootstrap-secret" className="setup-label">初始化密钥</label>
            <input id="setup-bootstrap-secret" type="password" value={bootstrapSecret}
              onChange={e => setBootstrapSecret(e.target.value)} placeholder="服务端配置的初始化密钥"
              autoComplete="off" required className="pw-input" />
          </div>
          <div className="setup-field">
            <label htmlFor="setup-user" className="setup-label">
              <Key className="icon-xs" /> 管理员用户名
            </label>
            <input id="setup-user" type="text" value={username}
              onChange={e => setUsername(e.target.value)} placeholder="至少 2 个字符"
              autoComplete="username" className="pw-input"
              onKeyDown={e => { if (e.key === 'Enter' && !e.shiftKey) pw1Ref.current?.focus(); }} />
          </div>

          <div className="setup-field">
            <label htmlFor="setup-pw1" className="setup-label">
              <Lock className="icon-xs" /> 管理员密码
            </label>
            <div className="pw-input-wrap">
              <input id="setup-pw1" ref={pw1Ref} type={showPw ? 'text' : 'password'} value={pw1}
                onChange={e => setPw1(e.target.value)} placeholder="至少 6 位字符"
                autoComplete="new-password" className="pw-input"
                onKeyDown={e => { if (e.key === 'Enter' && !e.shiftKey) pw2Ref.current?.focus(); }} />
              <button type="button" className="pw-toggle" onClick={() => setShowPw(!showPw)} tabIndex={-1} aria-label={showPw ? '隐藏密码' : '显示密码'}>
                {showPw ? <EyeOff className="icon-xs" /> : <Eye className="icon-xs" />}
              </button>
            </div>
          </div>

          <div className="setup-field">
            <label htmlFor="setup-pw2" className="setup-label">
              <ShieldAlert className="icon-xs" /> 确认密码
            </label>
            <div className="pw-input-wrap">
              <input id="setup-pw2" ref={pw2Ref} type={showPw ? 'text' : 'password'} value={pw2}
                onChange={e => setPw2(e.target.value)} placeholder="再次输入密码"
                autoComplete="new-password" className="pw-input" />
            </div>
          </div>

          {pw1 && (
            <div className="pw-strength">
              <div className="pw-strength-bar">
                <div className={`pw-strength-fill ${pw1.length < 6 ? 'weak' : pw1.length < 10 ? 'medium' : 'strong'}`}
                  style={{ width: `${Math.min(pw1.length * 10, 100)}%` }} />
              </div>
              <span className="pw-strength-label">{pw1.length < 6 ? '太短' : pw1.length < 10 ? '一般' : '良好'}</span>
            </div>
          )}

          <Button variant="default" className="w-full auth-btn" disabled={busy}>
            {busy ? <><Loader2 className="icon-sm spin" /> 配置中...</> : <><Key className="icon-sm" /> 创建管理员账号</>}
          </Button>
        </form>

        {msg && <div className="mt-4 p-2.5 rounded-md text-sm bg-destructive/10 border border-destructive/25 text-destructive" role="alert"><AlertTriangle className="icon-xs" /> {msg}</div>}
      </div>
    </div>
  );
}

function LoginScreen() {
  const [username, setUsername] = useState('');
  const [pw, setPw] = useState('');
  const [msg, setMsg] = useState('');
  const [busy, setBusy] = useState(false);
  const [showPw, setShowPw] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const pwRef = useRef<HTMLInputElement>(null);

  const doLogin = async (e?: React.FormEvent) => {
    e?.preventDefault();
    if (!username || !pw) { setMsg('请输入用户名和密码'); return; }
    setBusy(true); setMsg('');
    const { ok, data } = await req('POST', `${API}/auth/login`, { username, password: pw });
    if (ok) location.reload();
    else { setBusy(false); setMsg((data as { error?: string }).error || '登录失败'); }
  };

  useEffect(() => { setTimeout(() => inputRef.current?.focus(), 100); }, []);

  return (
    <div className="setup-wrapper">
      <div className="card card-narrow auth-card">
        <div className="auth-header">
          <div className="auth-icon"><Key className="icon-lg" /></div>
          <h1>管理员登录</h1>
          <p className="auth-subtitle">请输入管理员账号和密码以访问控制面板。</p>
        </div>

        <form onSubmit={doLogin}>
          <div className="setup-field">
            <label htmlFor="login-user" className="setup-label">
              <Key className="icon-xs" /> 用户名
            </label>
            <input id="login-user" ref={inputRef} type="text" value={username}
              onChange={e => setUsername(e.target.value)} placeholder="输入管理员用户名"
              autoComplete="username" className="pw-input"
              onKeyDown={e => { if (e.key === 'Enter' && !e.shiftKey) pwRef.current?.focus(); }} />
          </div>
          <div className="setup-field">
            <label htmlFor="login-pw" className="setup-label">
              <Lock className="icon-xs" /> 密码
            </label>
            <div className="pw-input-wrap">
              <input id="login-pw" ref={pwRef} type={showPw ? 'text' : 'password'} value={pw}
                onChange={e => setPw(e.target.value)} placeholder="输入管理员密码"
                autoComplete="current-password" className="pw-input" />
              <button type="button" className="pw-toggle" onClick={() => setShowPw(!showPw)} tabIndex={-1} aria-label={showPw ? '隐藏密码' : '显示密码'}>
                {showPw ? <EyeOff className="icon-xs" /> : <Eye className="icon-xs" />}
              </button>
            </div>
          </div>

          <Button variant="default" className="w-full auth-btn" disabled={busy}>
            {busy ? <><Loader2 className="icon-sm spin" /> 登录中...</> : <><LogOut className="icon-sm" /> 登录</>}
          </Button>
        </form>

        {msg && <div className="mt-4 p-2.5 rounded-md text-sm bg-destructive/10 border border-destructive/25 text-destructive" role="alert"><AlertTriangle className="icon-xs" /> {msg}</div>}
      </div>
    </div>
  );
}

async function doLogout() {
  await req('POST', `${API}/auth/logout`);
  // 清除本浏览器持久化的敏感数据（笔记/待办/同步基线）
  clearSensitiveLocalData();
  location.reload();
}
