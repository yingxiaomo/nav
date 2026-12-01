"use client";

import { useEffect } from "react";
import { useUIStore } from "@/lib/stores";

/**
 * 每 15 秒轮询后端健康检查端点，更新 backendAvailable 状态。
 *
 * 必须校验响应体是 {"status":"ok"} 的 JSON：带 SPA 回退的静态托管
 * （Vercel/Netlify catch-all、nginx try_files）会把 /api/v1/health
 * 回退成 index.html 且返回 200——只看状态码会把纯静态部署误判为
 * 后端可用，进而错误隐藏笔记/待办等入口、错误显示 AI/终端按钮。
 */
export function useBackendCheck() {
  const setBackendAvailable = useUIStore((s) => s.setBackendAvailable);

  useEffect(() => {
    let cancelled = false;
    let failStreak = 0;
    let retry: ReturnType<typeof setTimeout> | undefined;
    const check = () =>
      fetch("/api/v1/health")
        .then(async (r) => {
          if (!r.ok) return false;
          try {
            const data = await r.json();
            return data?.status === "ok";
          } catch {
            return false;
          }
        })
        .catch(() => false)
        .then((available) => {
          if (cancelled) return;
          if (available) {
            failStreak = 0;
            setBackendAvailable(true);
          } else {
            // 连续 2 次失败才判离线；且 unknown 只降级到 static——
            // 带构建标记的 backend 包在宕机时保持 backend（fail-closed）
            failStreak++;
            if (failStreak >= 2) setBackendAvailable(false);
            // 部署态未决期间不能保存：1.5 秒后快速复查，纯静态托管不必等 15 秒轮询
            else if (useUIStore.getState().deployMode === "unknown") retry = setTimeout(check, 1500);
          }
        });

    check();
    const timer = setInterval(check, 15000);
    return () => {
      cancelled = true;
      clearInterval(timer);
      clearTimeout(retry);
    };
  }, [setBackendAvailable]);
}
