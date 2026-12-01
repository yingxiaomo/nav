// /stats 命令 — 系统资源仪表
import type { CommandHandler } from "./registry";
import { apiGet } from "@/lib/utils/api";
import { metricStr } from "@/lib/types/monitor";

interface StatsResp {
  system?: {
    cpu: { usage: number; cores: number };
    memory: { used: number; total: number; usedPercent: number };
    disk: { used: number; total: number; usedPercent: number };
  };
}

export const handler: CommandHandler = async (_args, ctx) => {
  const { toast } = await import("sonner");
  const d = await apiGet<StatsResp>(null, "/api/v1/admin/monitor/all");
  const s = d?.system;
  if (!s) {
    toast.error("获取系统信息失败");
    ctx.setLoading(false);
    return;
  }
  // 非 Linux 后端用 -1 表示指标不支持，负值一律显示"—"（-1 / -1 核还会被算成 1% / 核）
  const gb = (b: number) => (b < 0 ? "—" : `${(b / 1073741824).toFixed(1)} GB`);
  const items = [
    { id: "cpu", title: `💻 CPU  ${metricStr(s.cpu.usage, "%")}  ·  ${metricStr(s.cpu.cores, " 核")}`, description: s.cpu.usage < 0 || s.cpu.cores <= 0 ? "—" : `${(s.cpu.usage / s.cpu.cores).toFixed(0)}% / 核` },
    { id: "mem", title: `🧠 内存  ${gb(s.memory.used)} / ${gb(s.memory.total)}`, description: metricStr(s.memory.usedPercent, "% 已用") },
    { id: "disk", title: `💾 磁盘  ${gb(s.disk.used)} / ${gb(s.disk.total)}`, description: metricStr(s.disk.usedPercent, "% 已用") },
  ];
  ctx.setGroups([{ label: "📊 系统资源", items }]);
  ctx.setLoading(false);
};

