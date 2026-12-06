// /docker 命令 — 容器管理
import type { CommandHandler } from "./registry";
import { apiGet, apiWrite } from "@/lib/utils/api";

const LOG_MAX_LINES = 100; // 与后端 tail=100 对齐
const LOG_TIMEOUT_MS = 2000;

// 日志接口是 follow=true 的 SSE 流，运行中的容器永不结束：读够行数或超时即中止，
// 面板关闭（signal）时也中止，否则连接一直占着后端全局 5 个日志流名额之一
async function readLogTail(containerName: string, signal?: AbortSignal): Promise<string[]> {
  if (signal?.aborted) return [];
  const controller = new AbortController();
  const abort = () => controller.abort();
  signal?.addEventListener("abort", abort);
  const timer = setTimeout(abort, LOG_TIMEOUT_MS);
  const lines: string[] = [];
  try {
    const res = await fetch(`/api/v1/admin/docker/logs/${encodeURIComponent(containerName)}`, { signal: controller.signal });
    if (controller.signal.aborted) return lines;
    if (!res.ok || !res.body) {
      const err = (await res.json().catch(() => null)) as { message?: string } | null;
      return [err?.message || `获取日志失败（HTTP ${res.status}）`];
    }
    const reader = res.body.getReader();
    controller.signal.addEventListener("abort", () => { reader.cancel().catch(() => {}); });
    const decoder = new TextDecoder();
    let buf = "";
    for (;;) {
      const { done, value } = await reader.read();
      if (done) return lines;
      buf += decoder.decode(value, { stream: true });
      // SSE 帧以空行分隔，只取 data 字段内容；event: end 表示日志已读完（容器已停止）
      const frames = buf.split("\n\n");
      buf = frames.pop() ?? "";
      for (const frame of frames) {
        const fields = frame.split("\n");
        if (fields.includes("event: end")) return lines;
        const data = fields.filter((f) => f.startsWith("data:")).map((f) => f.slice(f.startsWith("data: ") ? 6 : 5));
        if (data.length > 0) lines.push(data.join("\n"));
        if (lines.length >= LOG_MAX_LINES) return lines;
      }
    }
  } catch {
    return lines; // 超时或面板关闭：保留已读到的行
  } finally {
    clearTimeout(timer);
    signal?.removeEventListener("abort", abort);
    controller.abort();
  }
}

export const handler: CommandHandler = async (args, ctx) => {
  if (ctx.signal?.aborted) return;
  const argsStr = args.join(" ");
  const { toast } = await import("sonner");
  if (ctx.signal?.aborted) return;

  if (!argsStr) {
    try {
      const [conts, stats] = await Promise.all([
        apiGet<{ containers?: { id: string; name: string; image?: string; state?: string }[] }>(null, "/api/v1/admin/docker/containers", undefined, ctx.signal),
        // 后端返回 { stats: [...] }；当数组遍历会抛错，整个容器列表都显示失败
        apiGet<{ stats?: { name: string; cpuPercent?: number; memUsage?: number }[] }>(null, "/api/v1/admin/docker/stats", undefined, ctx.signal),
      ]);
      if (ctx.signal?.aborted) return;
      const statsMap: Record<string, { cpuPercent?: number; memUsage?: number }> = {};
      for (const s of stats?.stats || []) statsMap[s.name] = s;
      const items = (conts?.containers || []).map((c) => {
        const name = c.name.replace(/^\//, "");
        const st = statsMap[name];
        const info = st
          ? ` 💻${st.cpuPercent || "—"}% 🧠${(st.memUsage || 0) / 1048576 < 1024 ? ((st.memUsage || 0) / 1048576).toFixed(0) + "MB" : ((st.memUsage || 0) / 1073741824).toFixed(1) + "GB"}`
          : "";
        const desc = `${c.image?.split("/").pop()?.split(":")[0] || c.image} · ${c.state}${info}`;
        return { id: c.id, title: name, dockerName: name, description: desc };
      });
      ctx.setGroups([{ label: `Docker 容器 (${items.length})`, items }]);
    } catch {
      if (ctx.signal?.aborted) return;
      toast.error("获取容器列表失败");
    }
    ctx.setLoading(false);
    return;
  }

  const [action, ...nameParts] = args;
  const containerName = nameParts.join(" ");

  if (!containerName) {
    ctx.setGroups([{
      label: "Docker 操作", items: [
        { id: "ps", title: "📋 列出所有容器", description: "查看容器列表和资源占用", prefix: "docker", args: [] },
        { id: "restart", title: "🔄 重启容器", description: "docker restart <容器名>", prefix: "docker" },
        { id: "start", title: "▶️ 启动容器", description: "docker start <容器名>", prefix: "docker" },
        { id: "stop", title: "⏹️ 停止容器", description: "docker stop <容器名>", prefix: "docker" },
        { id: "logs", title: "📜 查看日志", description: "docker logs <容器名>", prefix: "docker" },
      ],
    }]);
    ctx.setLoading(false);
    return;
  }

  const validActions = ["start", "stop", "restart"];
  if (validActions.includes(action)) {
    const ok = await apiWrite(null, `/api/v1/admin/docker/${encodeURIComponent(containerName)}/${action}`, { method: "POST", signal: ctx.signal });
    if (ctx.signal?.aborted) return;
    if (ok) {
      toast.success(`Docker ${action} ${containerName} ✅`);
    } else {
      toast.error(`Docker ${action} 失败`);
    }
    ctx.closePalette();
  } else if (action === "logs") {
    const lines = await readLogTail(containerName, ctx.signal);
    if (ctx.signal?.aborted) return;
    ctx.setGroups([{ label: `日志: ${containerName}`, items: [{ id: "logs", title: lines.join("\n") || "(空)", description: "", multiline: true }] }]);
  } else {
    toast.error(`未知操作: ${action}，支持 start/stop/restart/logs`);
  }
  ctx.setLoading(false);
};
