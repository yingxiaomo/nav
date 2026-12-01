'use client';

import { useMemo } from 'react';
import { isPrivateHost } from '@/lib/utils';
import { useUIStore } from '@/lib/stores';
import { useStorageConfig } from './use-storage-config';

export interface MonitorConfig {
  baseUrl: string | null;
  authHeaders: Record<string, string>;
  isActive: boolean;
}

/** 显式配置优先；默认同源后端必须经过 deployMode 确认。 */
export function useMonitorConfig(): MonitorConfig {
  const deployMode = useUIStore(s => s.deployMode);
  const { config } = useStorageConfig();

  return useMemo(() => {
    const inactive: MonitorConfig = { baseUrl: null, authHeaders: {}, isActive: false };
    if (config?.type !== 'api-server') return inactive;
    const authHeaders: Record<string, string> = {};
    if (config.apiServer?.token) {
      authHeaders.Authorization = `Bearer ${config.apiServer.token}`;
    }
    const configuredUrl = config.apiServer?.baseUrl?.trim();
    if (!configuredUrl) {
      return deployMode === 'backend'
        ? { baseUrl: window.location.origin, authHeaders, isActive: true }
        : inactive;
    }
    const baseUrl = (/^https?:\/\//i.test(configuredUrl) ? configuredUrl : `http://${configuredUrl}`).replace(/\/+$/, '');
    try {
      if (!isPrivateHost(new URL(baseUrl).hostname)) return inactive;
    } catch {
      return inactive;
    }
    return { baseUrl, authHeaders, isActive: true };
  }, [config, deployMode]);
}
