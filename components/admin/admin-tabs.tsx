// ══════ 管理后台共享常量 & 工具函数 ══════

import type React from 'react';
import {
  LayoutDashboard, Folder, Link, CheckSquare, FileText,
  Monitor, Container, Save, Settings, ClipboardList, Loader2,
  ImageIcon,
} from 'lucide-react';
import type { Category, LinkItem, Todo, Note } from '@/lib/types';
import type { SystemInfo, CheckResult, MonitorData, LogData, ConfirmState } from '@/lib/types/monitor';
import { Card, CardContent } from '@/components/ui/card';
import { request } from '@/lib/utils/api';

export type TabId = 'overview' | 'cats' | 'bms' | 'todos' | 'notes' | 'monitor' | 'docker' | 'backup' | 'settings' | 'logs' | 'gallery';

export interface StatusInfo {
  setupRequired: boolean;
  loggedIn: boolean;
}

// 类型别名：管理后台使用的类型名与 lib/types 保持一致，消除重复定义
export type TodoItem = Todo;
export type NoteItem = Note;
export type { Category, LinkItem };
export type { SystemInfo, CheckResult, MonitorData, LogData, ConfirmState };

// ── API ──

export const API = '/api/v1';

export async function req<T = Record<string, unknown>>(method: string, path: string, body?: unknown): Promise<{ ok: boolean; status: number; data: T }> {
  const res = await request<T>(null, path, { method, body });
  if (res.ok) return { ok: true, status: res.status, data: res.data };
  const errBody = (res.data ?? {}) as { error?: string; message?: string };
  // 后端 error 是英文状态文本、message 才是中文说明；调用方都读 data.error，故把 message 优先填进 error
  const error = errBody.message || errBody.error;
  const fallback = (error ? { ...errBody, error } : { error: '无法连接后端' }) as T;
  return { ok: false, status: res.status, data: fallback };
}

// ── Tab config ──

export const TABS: { id: TabId; label: string; icon: React.ReactNode }[] = [
  { id: 'overview', label: '概览', icon: <LayoutDashboard className="icon-sm" /> },
  { id: 'cats', label: '分类', icon: <Folder className="icon-sm" /> },
  { id: 'bms', label: '书签', icon: <Link className="icon-sm" /> },
  { id: 'todos', label: '待办', icon: <CheckSquare className="icon-sm" /> },
  { id: 'notes', label: '笔记', icon: <FileText className="icon-sm" /> },
  { id: 'monitor', label: '监控', icon: <Monitor className="icon-sm" /> },
  { id: 'docker', label: 'Docker', icon: <Container className="icon-sm" /> },
  { id: 'backup', label: '备份', icon: <Save className="icon-sm" /> },
  { id: 'gallery', label: '图库', icon: <ImageIcon className="icon-sm" /> },
  { id: 'settings', label: '设置', icon: <Settings className="icon-sm" /> },
  { id: 'logs', label: '日志', icon: <ClipboardList className="icon-sm" /> },
];

// ── Shared sub-components ──

export function Spinner() {
  return <div className="flex justify-center py-8"><Loader2 className="size-5 animate-spin text-muted-foreground" /></div>;
}

export function StatCard({ value, label }: { value: number; label: string }) {
  return (
    <Card>
      <CardContent className="p-4 text-center">
        <div className="text-2xl font-extrabold text-foreground tracking-tight">{value}</div>
        <div className="text-xs text-muted-foreground mt-1">{label}</div>
      </CardContent>
    </Card>
  );
}

export function ProgressBar({ percent, color }: { percent: number; color?: string }) {
  return (
    <div className="flex items-center gap-2 flex-1">
      <div className="flex-1 h-2 rounded overflow-hidden bg-muted">
        <div className="h-full rounded transition-all duration-500" style={{ width: `${Math.min(percent, 100)}%`, background: color || (percent > 80 ? 'var(--destructive)' : percent > 50 ? 'var(--warning)' : 'var(--success, #4ade80)') }} />
      </div>
      <span className="text-xs shrink-0 text-muted-foreground">{percent}%</span>
    </div>
  );
}

// ── Format helpers ──

export function ft(s: number): string {
  const d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600), m = Math.floor((s % 3600) / 60);
  return (d ? d + '天' : '') + h + '小时' + m + '分';
}
