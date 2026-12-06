'use client';

import { useRef, useState } from 'react';
import { Button } from '@/components/ui/button';
import { Card, CardContent } from '@/components/ui/card';
import { API, ConfirmState } from '../admin-tabs';
import { request } from '@/lib/utils/api';
import { Download, Upload, RefreshCw, Trash2, Server, Loader2 } from 'lucide-react';
import { toast } from 'sonner';

export default function BackupTab({ showConfirm }: { showConfirm: (opts: Omit<ConfirmState, 'open'>) => void }) {
  const fileRef = useRef<HTMLInputElement>(null);
  const [importMsg, setImportMsg] = useState('');
  const [importing, setImporting] = useState(false);

  const svrFileRef = useRef<HTMLInputElement>(null);
  const [svrMsg, setSvrMsg] = useState('');
  const [svrImporting, setSvrImporting] = useState(false);

  const handleExport = async () => {
    const res = await request<unknown>(null, `${API}/data`);
    if (!res.ok) return;
    const blob = new Blob([JSON.stringify(res.data, null, 2)], { type: 'application/json' });
    const a = document.createElement('a');
    a.href = URL.createObjectURL(blob);
    a.download = `nav-${new Date().toISOString().slice(0, 10)}.json`;
    a.click();
    URL.revokeObjectURL(a.href);
  };

  const handleImport = async () => {
    const file = fileRef.current?.files?.[0];
    if (!file) return;
    showConfirm({
      title: '导入站点数据',
      description: '导入内容将与现有数据合并：同 ID 的条目和文件中包含的设置会被覆盖，其余数据保留，不影响监控目标和管理员配置。确定？',
      variant: 'destructive',
      confirmText: '导入',
      onConfirm: async () => {
        setImporting(true); setImportMsg('');
        try {
          const body: unknown = JSON.parse(await file.text());
          const current = await request(null, `${API}/data`);
          const etag = current.ok && current.headers?.get('ETag');
          if (!etag) { setImportMsg('❌ 无法读取当前站点数据版本'); return; }
          const result = await request<{ error?: string; message?: string }>(null, `${API}/data`, {
            method: 'PUT', body, headers: { 'If-Match': etag },
          });
          setImportMsg(result.ok ? '✅ 已恢复' : `❌ ${result.data?.message || result.data?.error || '导入失败'}`);
        } catch {
          setImportMsg('❌ 文件不是有效的 JSON');
        } finally {
          setImporting(false);
        }
      },
    });
  };

  const handleReset = () => {
    showConfirm({
      title: '重置站点数据',
      description: '确定清空全部站点数据？此操作不可恢复！',
      variant: 'destructive',
      confirmText: '清空数据',
      onConfirm: async () => {
        // PUT /data 是增量合并，空数组不会清表；先取当前全部 ID 再显式删除（书签随分类级联删除）
        type Ids = { id: string }[] | undefined;
        const cur = await request<{ error?: string; message?: string; categories?: Ids; todos?: Ids; notes?: Ids }>(null, `${API}/data`);
        const etag = cur.ok && cur.headers?.get('ETag');
        if (!cur.ok || !etag) { toast.error(cur.data?.message || cur.data?.error || '读取站点数据失败'); return; }
        const ids = (list: Ids) => (list ?? []).map(x => x.id);
        const { ok, data } = await request<{ error?: string; message?: string }>(null, `${API}/data`, {
          method: 'PUT', headers: { 'If-Match': etag }, body: {
            settings: { title: 'Clean Nav', wallpaper: '', wallpaperType: 'local', wallpaperList: [], blurLevel: 'medium' },
            pinnedLinks: [],
            deletedCategoryIds: ids(cur.data.categories),
            deletedTodoIds: ids(cur.data.todos),
            deletedNoteIds: ids(cur.data.notes),
          },
        });
        if (ok) toast.success('站点数据已清空');
        else toast.error(data?.message || data?.error || '清空失败');
      },
    });
  };

  const handleServerExport = async () => {
    try {
      const res = await fetch(`${API}/admin/backup`, { cache: 'no-store' });
      if (!res.ok) {
        const error: { message?: string } | null = await res.json().catch(() => null);
        toast.error(error?.message || (res.status === 413 ? '全量备份超过 10 MiB' : '导出全量备份失败'));
        return;
      }
      const a = document.createElement('a');
      a.href = URL.createObjectURL(await res.blob());
      a.download = `nav-server-full-${new Date().toISOString().slice(0, 10)}.json`;
      a.click();
      URL.revokeObjectURL(a.href);
    } catch {
      toast.error('导出全量备份失败');
    }
  };

  const handleServerImport = async () => {
    const file = svrFileRef.current?.files?.[0];
    if (!file) return;
    showConfirm({
      title: '恢复全量备份',
      description: '全量恢复将覆盖站点数据与监控目标，但保留管理员登录，确定？',
      variant: 'destructive',
      confirmText: '恢复',
      onConfirm: async () => {
        setSvrImporting(true); setSvrMsg('');
        try {
          const res = await fetch(`${API}/admin/backup`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: file,
          });
          const data: { warning?: string; message?: string } | null = await res.json().catch(() => null);
          if (res.ok) {
            const warn = data?.warning;
            setSvrMsg(warn ? `✅ 已恢复（注意: ${warn}）` : '✅ 已恢复（管理员登录已保留）');
          } else {
            setSvrMsg(`❌ ${data?.message || (res.status === 413 ? '全量备份超过 10 MiB' : '恢复失败')}`);
          }
        } catch {
          setSvrMsg('❌ 无法连接后端');
        } finally {
          setSvrImporting(false);
        }
      },
    });
  };

  return (
    <div>
      {/* ── 导出站点数据 ── */}
      <Card className="mb-2.5">
        <CardContent className="p-4">
          <h3 className="flex items-center gap-1.5 text-sm font-semibold">
            <Download className="size-4 text-muted-foreground shrink-0" />
            <span>导出站点数据</span>
          </h3>
          <p className="text-xs text-muted-foreground mb-2">分类、书签、待办、笔记、设置 — 可用于跨设备数据迁移</p>
          <Button variant="default" size="sm" onClick={handleExport}><Download className="size-3.5" /> 导出站点数据</Button>
        </CardContent>
      </Card>

      {/* ── 导入站点数据 ── */}
      <div className="border border-border rounded-lg p-4 mb-2.5 bg-background/30">
        <h3 className="flex items-center gap-1.5 text-sm font-semibold mb-1">
          <Upload className="size-4 text-muted-foreground shrink-0" />
          <span>导入站点数据</span>
        </h3>
        <p className="text-xs text-muted-foreground mb-2">
          从 JSON 文件恢复站点数据，<strong>不影响监控目标和管理员配置</strong>
        </p>
        <input ref={fileRef} type="file" accept=".json" className="text-xs mb-2 block" />
        <Button variant="destructive" size="sm" disabled={importing} onClick={handleImport}>
          {importing ? <><Loader2 className="size-3.5 animate-spin" /> 恢复中...</> : <><Upload className="size-3.5" /> 恢复数据</>}
        </Button>
        {importMsg && (
          <div className={`mt-2 p-2 rounded text-xs ${importMsg.startsWith('✅') ? 'bg-green-500/10 border border-green-500/25 text-green-700 dark:text-green-400' : 'bg-destructive/10 border border-destructive/25 text-destructive'}`}>
            {importMsg}
          </div>
        )}
      </div>

      {/* ── 重置站点数据 ── */}
      <Card className="mb-2.5">
        <CardContent className="p-4">
          <h3 className="flex items-center gap-1.5 text-sm font-semibold">
            <RefreshCw className="size-4 text-muted-foreground shrink-0" />
            <span>重置站点数据</span>
          </h3>
          <p className="text-xs text-destructive mb-2">
            清空分类、书签、待办、笔记、设置，<strong>不影响监控目标和管理员登录</strong>
          </p>
          <Button variant="destructive" size="sm" onClick={handleReset}><Trash2 className="size-3.5" /> 清空站点数据</Button>
        </CardContent>
      </Card>

      {/* ── 服务端全量备份 ── */}
      <hr className="border-border my-4" />
      <h3 className="flex items-center gap-1.5 text-sm text-primary/80 font-semibold mb-2">
        <Server className="size-4 shrink-0" />
        <span>服务端全量备份</span>
      </h3>
      <p className="text-xs text-muted-foreground mb-3">
        包含<strong>所有数据</strong>（站点数据 + 监控目标），适用于服务器迁移/灾备恢复。
      </p>

      <Card className="mb-2.5">
        <CardContent className="p-4">
          <h3 className="flex items-center gap-1.5 text-sm font-semibold">
            <Download className="size-4 text-muted-foreground shrink-0" />
            <span>导出全量备份</span>
          </h3>
          <p className="text-xs text-muted-foreground mb-2">包含站点数据 + 监控目标，不含内部密钥</p>
          <Button variant="default" size="sm" onClick={handleServerExport}><Download className="size-3.5" /> 导出全量备份</Button>
        </CardContent>
      </Card>

      <div className="border border-border rounded-lg p-4 mb-2.5 bg-background/30">
        <h3 className="flex items-center gap-1.5 text-sm font-semibold mb-1">
          <Upload className="size-4 text-muted-foreground shrink-0" />
          <span>恢复全量备份</span>
        </h3>
        <p className="text-xs text-muted-foreground mb-2">
          覆盖站点数据与监控目标，<strong>管理员登录会保留</strong>。仅支持不超过 10 MiB 的全量备份。
        </p>
        <input ref={svrFileRef} type="file" accept=".json" className="text-xs mb-2 block" />
        <Button variant="destructive" size="sm" disabled={svrImporting} onClick={handleServerImport}>
          {svrImporting ? <><Loader2 className="size-3.5 animate-spin" /> 恢复中...</> : <><Upload className="size-3.5" /> 恢复全量数据</>}
        </Button>
        {svrMsg && (
          <div className={`mt-2 p-2 rounded text-xs ${svrMsg.startsWith('✅') ? 'bg-green-500/10 border border-green-500/25 text-green-700 dark:text-green-400' : 'bg-destructive/10 border border-destructive/25 text-destructive'}`}>
            {svrMsg}
          </div>
        )}
      </div>
    </div>
  );
}
