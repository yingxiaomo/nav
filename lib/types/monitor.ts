// 监控面板共享类型和工具函数
// 合并自 components/features/monitor-types.ts 和 components/admin/admin-tabs.tsx

// 非 Linux 后端对不支持的指标一律返回 -1
export interface SystemInfo {
  cpu: { usage: number; cores: number };
  memory: { total: number; used: number; usedPercent: number };
  disk: { total: number; used: number; usedPercent: number };
  uptime: number;
}

export interface CheckResult {
  id: string; name: string; url: string;
  status: 'ok' | 'timeout' | 'error';
  latency: number | null;
  lastCheck?: number | null;
}

export interface MonitorData {
  targets: { id: string; name: string; url: string }[];
  results: CheckResult[];
}

export interface TargetInfo {
  id: string; name: string; url: string; icon?: string;
  mac?: string; sshUser?: string; sshPass?: string;
}

export interface ContainerInfo {
  id: string; name: string; image: string;
  state: string; status: string; ports: string; created: string;
}

export interface ContainerStats {
  name: string; cpuPercent: number;
  memUsage: number; memLimit: number; memPercent: number;
}

export interface MonitorEditTarget {
  id: string; name: string; icon?: string;
  url?: string; mac?: string;
  sshUser?: string; sshPass?: string;
}

export interface LogData {
  lines: string[];
}

export interface ConfirmState {
  open: boolean;
  title: string;
  description: string;
  confirmText?: string;
  variant?: 'default' | 'destructive';
  loading?: boolean;
  onConfirm: () => void;
}

/** 指标数值加单位；负值（-1 = 后端不支持）显示为"—" */
export const metricStr = (v: number | undefined, unit = '') => (v == null || v < 0 ? '—' : `${v}${unit}`);

/** 格式化秒数为中文时长字符串 */
export const uptimeStr = (s: number) => {
  if (s < 0) return '—';
  const d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600),
        m = Math.floor((s % 3600) / 60), sec = Math.floor(s % 60);
  return `${d}天${h}时${m}分${sec}秒`;
};

export const serverName = typeof window !== 'undefined'
  ? (window.location.hostname === 'localhost' ? '本地服务器' : window.location.hostname)
  : '服务器';

/** 从 Docker 端口字符串提取第一个宿主机 IP:端口的 URL */
export function parseContainerUrl(ports: string): string | null {
  const m = ports.match(/(\d+):\d+/);
  if (m) return `http://${window.location.hostname}:${m[1]}`;
  return null;
}
