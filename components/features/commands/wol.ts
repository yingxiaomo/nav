// /wol 命令 — Wake-on-LAN 唤醒设备
import type { CommandHandler } from "./registry";
import { apiGet, request } from "@/lib/utils/api";

export const handler: CommandHandler = async (args, ctx) => {
  const { toast } = await import("sonner");
  // 唤醒接口按监控目标 id 读取 MAC，只有配置了 MAC 的监控目标能唤醒
  const d = await apiGet<{ targets?: { id: string; name: string; mac?: string }[] }>(null, "/api/v1/admin/monitor/checks");
  const devices = (d?.targets || []).filter(t => t.mac);
  const argsStr = args.join(" ");

  if (!argsStr) {
    ctx.setGroups([{
      label: "可唤醒设备",
      items: devices.length > 0
        ? devices.map(t => ({ id: t.id, title: t.name, description: `发送 WOL 魔术包 · ${t.mac}`, prefix: "wol", args: [t.name] }))
        : [{ id: "none", title: "没有可唤醒的设备", description: "请先在监控编辑弹窗中配置 MAC 地址" }],
    }]);
    ctx.setLoading(false);
    return;
  }

  const target = devices.find(t => t.name === argsStr);
  if (!target) {
    toast.error(`未找到已配置 MAC 的设备 "${argsStr}"`);
    ctx.setLoading(false);
    return;
  }
  const res = await request<{ message?: string }>(null, `/api/v1/admin/monitor/wol/${encodeURIComponent(target.id)}`, { method: "POST" });
  if (res.ok) {
    toast.success(`已发送 WOL 唤醒包到 ${target.name}`);
  } else {
    toast.error(`WOL 唤醒失败：${res.data?.message || "请确认登录状态"}`);
  }
  ctx.closePalette();
  ctx.setLoading(false);
};
