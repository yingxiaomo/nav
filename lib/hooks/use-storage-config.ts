'use client';

import { useCallback, useMemo, useSyncExternalStore } from 'react';
import { STORAGE_CONFIG_KEY, createAdapter, type StorageConfig, type StorageAdapter } from '../adapters/storage';
import { GITHUB_CONFIG_KEY } from '../adapters/github';
import { useUIStore } from '../stores';

const CONFIG_CHANGED = 'nav-storage-config-changed';
const subscribeConfig = (notify: () => void) => {
  window.addEventListener('storage', notify);
  window.addEventListener(CONFIG_CHANGED, notify);
  return () => {
    window.removeEventListener('storage', notify);
    window.removeEventListener(CONFIG_CHANGED, notify);
  };
};
const configSnapshot = () => JSON.stringify([
  localStorage.getItem(STORAGE_CONFIG_KEY), localStorage.getItem(GITHUB_CONFIG_KEY),
]);

/**
 * 从 localStorage 读取存储配置，支持旧版配置自动迁移
 */
export function useStorageConfig() {
  const getEffectiveConfig = useCallback((): StorageConfig | null => {
    if (typeof window === 'undefined') return null;

    let storageConfigStr = localStorage.getItem(STORAGE_CONFIG_KEY);
    if (storageConfigStr) {
      // 兼容 base64 编码格式：仅在内存中解码用于解析，
      // 不回写明文（回写会主动抹掉对 token/密钥的目视遮挡）。
      if (storageConfigStr.startsWith('__b64__')) {
        try {
          storageConfigStr = atob(storageConfigStr.slice(7));
        } catch { /* 解码失败，忽略 */
        }
      }
      try {
        const rawConfig = JSON.parse(storageConfigStr);

        // 旧版配置迁移：扁平 settings → 新版 StorageConfig
        if (rawConfig.settings && Object.keys(rawConfig.settings).length > 0) {
          const oldSettings = rawConfig.settings;
          if (rawConfig.type === 'github' && !rawConfig.github) {
            rawConfig.github = oldSettings;
          } else if (rawConfig.type === 's3' && !rawConfig.s3) {
            rawConfig.s3 = oldSettings;
          } else if (rawConfig.type === 'webdav' && !rawConfig.webdav) {
            rawConfig.webdav = oldSettings;
          } else if (rawConfig.type === 'gist' && !rawConfig.gist) {
            rawConfig.gist = oldSettings;
          } else if (rawConfig.type === 'dropbox' && !rawConfig.dropbox) {
            rawConfig.dropbox = oldSettings;
          } else if (rawConfig.type === 'googledrive' && !rawConfig.googledrive) {
            rawConfig.googledrive = oldSettings;
          } else if (rawConfig.type === 'api-server' && !rawConfig.apiServer) {
            rawConfig.apiServer = oldSettings;
          }
          delete rawConfig.settings;
          const migrated = JSON.stringify(rawConfig);
          localStorage.setItem(STORAGE_CONFIG_KEY, localStorage.getItem(STORAGE_CONFIG_KEY)?.startsWith('__b64__')
            ? '__b64__' + btoa(migrated) : migrated);
        }

        return rawConfig as StorageConfig;
      } catch (e) {
        console.error("Error parsing storage config", e);
      }
    }

    // 最旧版 GitHub 配置迁移
    const githubConfigStr = localStorage.getItem(GITHUB_CONFIG_KEY);
    if (githubConfigStr) {
      try {
        const githubSettings = JSON.parse(githubConfigStr);
        const migrated: StorageConfig = { type: 'github', github: githubSettings };
        localStorage.setItem(STORAGE_CONFIG_KEY, JSON.stringify(migrated));
        return migrated;
      } catch (e) {
        console.error("Error parsing legacy github config", e);
      }
    }

    // 只有探测到后端才默认启用同源 API；初始 backendAvailable=true 不是证据。
    if (useUIStore.getState().deployMode === 'backend') {
      return { type: 'api-server', apiServer: { baseUrl: '', token: '' } };
    }

    return null;
  }, []);

  // 懒加载工厂：adapter 按需动态导入，避免云同步 SDK 撑起首屏 bundle
  const getAdapter = useCallback((config: StorageConfig): Promise<StorageAdapter | null> => {
    return createAdapter(config);
  }, []);

  const deployMode = useUIStore(s => s.deployMode);
  const storedConfig = useSyncExternalStore(subscribeConfig, configSnapshot, () => '');
  // eslint-disable-next-line react-hooks/exhaustive-deps -- deployMode/storedConfig 变化时须重新读取 localStorage 与 store
  const config = useMemo(() => getEffectiveConfig(), [getEffectiveConfig, deployMode, storedConfig]);
  const setConfig = useCallback((next: StorageConfig) => {
    localStorage.setItem(STORAGE_CONFIG_KEY, JSON.stringify(next));
    window.dispatchEvent(new Event(CONFIG_CHANGED));
  }, []);

  return { config, setConfig, getEffectiveConfig, getAdapter };
}
