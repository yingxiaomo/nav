"use client";

import { useState, useEffect, useCallback, useRef } from "react";
import { useMonitorConfig } from "@/lib/hooks/use-monitor-config";
import {
  SystemInfo, CheckResult, TargetInfo, ContainerInfo, ContainerStats,
} from "@/lib/types/monitor";

interface MonitorData {
  sys: SystemInfo | null;
  checks: CheckResult[];
  targets: TargetInfo[];
  containers: ContainerInfo[];
  containerStats: ContainerStats[];
  dockerMeta: Record<string, { label?: string; icon?: string; url?: string; order?: number }>;
  uptime: number;
}

const EMPTY_MONITOR_DATA: MonitorData = {
  sys: null, checks: [], targets: [], containers: [], containerStats: [], dockerMeta: {}, uptime: 0,
};

export function useMonitorData() {
  const config = useMonitorConfig();
  const [snapshot, setSnapshot] = useState<{ baseUrl: string | null; data: MonitorData }>({
    baseUrl: null, data: EMPTY_MONITOR_DATA,
  });
  const requestVersion = useRef(0);

  const fetchData = useCallback(async () => {
    const version = ++requestVersion.current;
    if (!config.isActive || !config.baseUrl) return;
    try {
      const res = await fetch(`${config.baseUrl}/api/v1/admin/monitor/all`, {
        headers: { ...config.authHeaders },
      });
      if (!res.ok || version !== requestVersion.current) return;
      const d = await res.json();
      if (version !== requestVersion.current) return;
      setSnapshot({ baseUrl: config.baseUrl, data: {
        sys: d.system || null,
        checks: d.results || [],
        targets: d.targets || [],
        containers: d.containers || [],
        // 键名以后端 MonitorAllResponse 为准（stats / metadata）
        containerStats: d.stats || [],
        dockerMeta: d.metadata || {},
        uptime: d.system?.uptime || 0,
      } });
    } catch {}
  }, [config.baseUrl, config.isActive, config.authHeaders]);

  useEffect(() => {
    // eslint-disable-next-line react-hooks/set-state-in-effect -- setState 只发生在 await 之后
    fetchData();
    const timer = setInterval(fetchData, 30000);
    return () => clearInterval(timer);
  }, [fetchData]);

  // 停用或切换后端后不展示旧后端的数据
  const data = config.isActive && snapshot.baseUrl === config.baseUrl ? snapshot.data : EMPTY_MONITOR_DATA;
  return { ...data, refresh: fetchData };
}
