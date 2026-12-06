'use client';

import { useState, useEffect } from 'react';
import { Button } from '@/components/ui/button';
import { req, API } from '../admin-tabs';
import { Lock, Eye, EyeOff, Loader2, Bell } from 'lucide-react';

export default function SettingsTab() {
  // 密码
  const [pwCurrent, setPwCurrent] = useState('');
  const [pwNew, setPwNew] = useState('');
  const [pwMsg, setPwMsg] = useState('');
  const [pwBusy, setPwBusy] = useState(false);
  const [pwSuccess, setPwSuccess] = useState(false);
  const [showPw, setShowPw] = useState(false);

  // 通知配置
  const [notifyEnabled, setNotifyEnabled] = useState(false);
  const [appriseUrl, setAppriseUrl] = useState('');
  const [cooldown, setCooldown] = useState(30);
  const [notifyBusy, setNotifyBusy] = useState(false);
  const [notifyMsg, setNotifyMsg] = useState('');

  // 读取通知配置
  useEffect(() => {
    req('GET', `${API}/settings/monitor_notify`).then(({ ok, data }) => {
      if (ok && data?.value) { try { const v = JSON.parse(data.value as string); setNotifyEnabled(v.enabled || false); setAppriseUrl(v.apprise_url || ''); setCooldown(v.cooldown_minutes || 30); } catch {} }
    });
  }, []);

  const saveNotify = async () => {
    setNotifyBusy(true); setNotifyMsg('');
    const { ok } = await req('PUT', `${API}/settings`, { monitor_notify: JSON.stringify({ enabled: notifyEnabled, apprise_url: appriseUrl, cooldown_minutes: cooldown }) });
    setNotifyBusy(false);
    setNotifyMsg(ok ? '✅ 已保存' : '❌ 保存失败');
  };

  const testNotify = async () => {
    setNotifyBusy(true); setNotifyMsg('测试发送中…');
    // 先保存当前表单配置，再据此发送测试通知
    const saved = await req('PUT', `${API}/settings`, { monitor_notify: JSON.stringify({ enabled: notifyEnabled, apprise_url: appriseUrl, cooldown_minutes: cooldown }) });
    if (!saved.ok) {
      setNotifyBusy(false);
      setNotifyMsg(`❌ ${(saved.data as { error?: string })?.error || '保存失败'}`);
      return;
    }
    const { ok, data } = await req('POST', `${API}/admin/monitor/test-notify`);
    setNotifyBusy(false);
    setNotifyMsg(ok ? '✅ 测试通知已发送，请查收' : `❌ ${(data as { error?: string })?.error || '发送失败'}`);
  };

  const inputCls = "w-full px-3 py-2 rounded-md text-sm bg-background border border-border outline-none focus:border-primary/50 transition-colors";

  return (
    <div className="space-y-6">
      {/* ── 管理员密码 ── */}
      <section>
        <h3 className="flex items-center gap-1.5 text-sm font-semibold mb-3"><Lock className="size-4 shrink-0" /><span>管理员密码</span></h3>
        {pwSuccess ? (
          <div className="p-3 rounded-md bg-green-500/10 border border-green-500/25 text-sm text-green-600">密码已修改，<a href="/admin" className="underline font-medium">请重新登录</a></div>
        ) : (
          <div className="space-y-2 max-w-sm">
            <div className="relative">
              <input type={showPw ? "text" : "password"} value={pwCurrent} onChange={e => setPwCurrent(e.target.value)} placeholder="当前密码" className={inputCls} />
              <button className="absolute right-2 top-1/2 -translate-y-1/2 text-muted-foreground" onClick={() => setShowPw(!showPw)}>{showPw ? <EyeOff className="size-4" /> : <Eye className="size-4" />}</button>
            </div>
            <input type="password" value={pwNew} onChange={e => setPwNew(e.target.value)} placeholder="新密码（至少6位）" className={inputCls} />
            <Button variant="default" size="sm" disabled={pwBusy || !pwCurrent || pwNew.length < 6} onClick={async () => {
              setPwBusy(true); setPwMsg('');
              const { ok, data } = await req('POST', `${API}/auth/change-password`, { currentPassword: pwCurrent, newPassword: pwNew });
              setPwBusy(false);
              if (ok) setPwSuccess(true);
              else setPwMsg((data as { error?: string }).error || '修改失败');
            }}>{pwBusy ? <><Loader2 className="size-3.5 animate-spin" /> 修改中...</> : '修改密码'}</Button>
            {pwMsg && <div className="p-2 rounded text-xs bg-destructive/10 border border-destructive/25 text-destructive">{pwMsg}</div>}
          </div>
        )}
      </section>

      {/* ── 监控通知 ── */}
      <section className="border-t border-border/40 pt-4">
        <h3 className="flex items-center gap-1.5 text-sm font-semibold mb-1"><Bell className="size-4 shrink-0" /><span>监控通知</span></h3>
        <p className="text-[11px] text-muted-foreground mb-3">服务离线时推送到 Apprise，支持 Discord / Slack 等</p>
        <div className="space-y-2 max-w-sm">
          <label className="flex items-center gap-2 text-sm"><input type="checkbox" checked={notifyEnabled} onChange={e => setNotifyEnabled(e.target.checked)} /> 启用通知</label>
          <input value={appriseUrl} onChange={e => setAppriseUrl(e.target.value)} placeholder="Apprise API 地址（可选）" className={inputCls} />
          <input value={cooldown} onChange={e => setCooldown(Number(e.target.value))} type="number" min={1} placeholder="冷却时间（分钟，默认 30）" className={inputCls} />
          <div className="flex items-center gap-2 flex-wrap">
            <Button variant="outline" size="sm" onClick={saveNotify} disabled={notifyBusy}>{notifyBusy ? <Loader2 className="size-3.5 animate-spin" /> : null} 保存通知配置</Button>
            <Button variant="ghost" size="sm" onClick={testNotify} disabled={notifyBusy || !appriseUrl}><Bell className="size-3.5" /> 发送测试</Button>
            {notifyMsg && <span className="text-xs text-muted-foreground">{notifyMsg}</span>}
          </div>
        </div>
      </section>
    </div>
  );
}
