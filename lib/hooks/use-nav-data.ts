"use client";

import { useState, useEffect, useCallback, useRef, type SetStateAction } from "react";
import type { ApiServerAdapter, ApiServerSaveMetadata } from '../adapters/api-server-adapter';
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import type { DataSchema } from "../types/types";
import { DEFAULT_DATA, Category, Todo, Note, LinkItem } from "../types/types";
import { StorageAdapter, StorageConfig } from "../adapters/storage";
import { toast } from "sonner";
import { convertToWebP } from '../utils/image-utils';
import { deepEqual } from '../utils/common';
import { mergeCategories, mergeItems } from '../utils/data-merge';
import { useStorageConfig } from './use-storage-config';
import { withBasePath } from '../utils/paths';
import { useUIStore } from '../stores';

export const LOCAL_DATA_KEY = "clean-nav-local-data";
const LAST_SYNC_KEY = "clean-nav-sync-data";

type SyncCollection = 'categories' | 'todos' | 'notes';
function deletedIds(previous: DataSchema | null, current: DataSchema, key: SyncCollection): string[] | undefined {
  if (!previous || !Array.isArray(previous[key]) || !Array.isArray(current[key])) return undefined;
  const currentIds = new Set(current[key]!.map(item => item.id));
  return previous[key]!.map(item => item.id).filter(id => !currentIds.has(id));
}

export const saveMetadata = (previous: DataSchema | null, current: DataSchema) => ({
  deletedCategoryIds: deletedIds(previous, current, 'categories'),
  deletedTodoIds: deletedIds(previous, current, 'todos'),
  deletedNoteIds: deletedIds(previous, current, 'notes'),
});

const normalizeWallpaperPaths = (data: DataSchema): DataSchema => {
  const normalize = (path: string) => path.startsWith('/wallpapers/') ? withBasePath(path) : path;
  return {
    ...data,
    settings: {
      ...data.settings,
      wallpaper: normalize(data.settings.wallpaper),
      wallpaperList: (data.settings.wallpaperList || []).map(normalize),
    },
  };
};

const fetchRemoteData = async (config: StorageConfig, getAdapter: (config: StorageConfig) => Promise<StorageAdapter | null>): Promise<DataSchema | null> => {
  const adapter = await getAdapter(config);
  // 配置不完整时没有适配器：按加载失败处理（保持未就绪并提示），不能当成"云端没有数据"
  if (!adapter) throw new Error("存储配置不完整，请在设置的云同步页补全");
  const data = await adapter.load();
  return data ? normalizeWallpaperPaths(data) : null;
};

const saveData = async (params: {
  data: DataSchema;
  config: StorageConfig;
  getAdapter: (config: StorageConfig) => Promise<StorageAdapter | null>;
  metadata?: ApiServerSaveMetadata;
}): Promise<boolean> => {
  const { data, config, getAdapter, metadata } = params;
  const adapter = await getAdapter(config);
  if (!adapter) return false;
  return config.type === 'api-server'
    ? (adapter as ApiServerAdapter).save(data, metadata)
    : adapter.save(data);
};

export function useNavData(initialWallpapers: string[]) {
  const [isReady, setIsReady] = useState(false);
  const [hasUnsavedChanges, setHasUnsavedChanges] = useState(false);
  const [syncError, setSyncError] = useState(false);
  const [data, setData] = useState<DataSchema>(() => {
    const dataCopy = JSON.parse(JSON.stringify(DEFAULT_DATA));
    if (initialWallpapers.length > 0) {
      dataCopy.settings.wallpaperList = [...initialWallpapers];
    }
    return dataCopy;
  });

  const queryClient = useQueryClient();
  const dataRef = useRef(data);
  const versionRef = useRef(0);
  const saveQueueRef = useRef<Promise<void>>(Promise.resolve());
  // undefined = 当前快照尚未应用；null = 已应用"远端还没有数据文件"
  const [appliedRemoteData, setAppliedRemoteData] = useState<DataSchema | null | undefined>(undefined);
  // 本标签页最近一次应用的远端快照或保存成功的快照（key 为存储配置）。删除列表只按它计算：
  // LAST_SYNC 由所有标签页共享，别处新建的条目不在本页数据里，会被当成本页删除
  const syncBaseRef = useRef<{ key: string; data: DataSchema | null } | null>(null);
  const deployMode = useUIStore(state => state.deployMode);
  useEffect(() => { dataRef.current = data; }, [data]);

  const { config, getEffectiveConfig, getAdapter } = useStorageConfig();
  const initialWallpapersRef = useRef(initialWallpapers);

  // ── 本地持久化 ──
  const updateLocalAndState = useCallback((newData: DataSchema) => {
    versionRef.current++;
    dataRef.current = newData;
    setData(newData);
    setHasUnsavedChanges(true);
    if (typeof window !== 'undefined') {
      localStorage.setItem(LOCAL_DATA_KEY, JSON.stringify(newData));
    }
  }, []);

  // ── 初始化 ──
  useEffect(() => {
    const wallpapers = initialWallpapersRef.current;
    let cancelled = false;
    async function initData() {
      const cfg = getEffectiveConfig();
      // Docker mode: 不依赖 localStorage，纯后端驱动
      if (cfg?.type === 'api-server') {
        setIsReady(true);
        return;
      }

      try {
        let loadedFromStorage = false;

        if (typeof window !== 'undefined') {
          const localDataString = localStorage.getItem(LOCAL_DATA_KEY);
          if (localDataString) {
            try {
              const localData = normalizeWallpaperPaths(JSON.parse(localDataString) as DataSchema);
              if (wallpapers.length > 0 && (!localData.settings.wallpaperList || localData.settings.wallpaperList.length === 0)) {
                localData.settings.wallpaperList = [...wallpapers];
              }
              dataRef.current = localData;
              setData(localData);
              loadedFromStorage = true;
            } catch (e) {
              console.error("Failed to parse local data", e);
            }
          }
        }

        if (!loadedFromStorage && !cfg) {
          try {
            const res = await fetch(withBasePath("/data.json"));
            if (res.ok) {
              const fetchedData = normalizeWallpaperPaths(await res.json() as DataSchema);
              if (cancelled) return;
              const finalData = { ...fetchedData, todos: [], notes: [] };
              if (wallpapers.length > 0) finalData.settings.wallpaperList = [...wallpapers];
              dataRef.current = finalData;
              setData(finalData);
              if (typeof window !== 'undefined') {
                localStorage.setItem(LOCAL_DATA_KEY, JSON.stringify(finalData));
              }
            }
          } catch {
            console.log("No deployed data.json found.");
          }
        }
      } catch (err) {
        console.error("Initialization error", err);
        setSyncError(true);
      } finally {
        if (!cancelled) setIsReady(true);
      }
    }
    initData();
    return () => { cancelled = true; };
  }, [config, getEffectiveConfig]);

  // ── React Query：主动拉取云端数据 ──
  const { data: remoteData, error: remoteError } = useQuery({
    queryKey: ['navData', JSON.stringify(getEffectiveConfig())],
    queryFn: async () => {
      const config = getEffectiveConfig();
      if (!config) return null;
      return fetchRemoteData(config, getAdapter);
    },
    enabled: isReady && !!getEffectiveConfig(),
    refetchOnWindowFocus: false,
    refetchInterval: false,
    staleTime: 10 * 60 * 1000,
    retry: 1,
  });

  // 适配器加载失败会抛错：查询进入 error 状态、就绪门控保持关闭；固定 id 让重复失败只替换提示
  useEffect(() => {
    if (remoteError) toast.error("云端数据加载失败，暂不能保存", { id: 'nav-data-load-error', description: remoteError.message });
  }, [remoteError]);

  // ── 处理远程数据 ──
  // api-server（Docker）与静态模式统一走基线合并：后端/云端是"已保存数据"
  // 的权威源，本地未保存的编辑通过三方合并保留。
  // 历史 bug：api-server 模式曾直接 setData(remoteData) 跳过合并——
  // 本地未保存的笔记/待办在刷新后被后端旧数据覆盖丢失（1cc370e 的
  // 修复声明夸大：合并语义修复只作用于 static 分支，触不到这里）。
  useEffect(() => {
    if (remoteData === undefined) return;
    const cfg = getEffectiveConfig();
    const key = JSON.stringify(cfg);
    // null 只表示远端还没有数据文件（新位置）：沿用本地数据并记为已应用，保存时会创建它
    if (remoteData === null) {
      syncBaseRef.current = { key, data: null };
      localStorage.removeItem(LAST_SYNC_KEY);
    } else {
      const currentData = dataRef.current;
      const localTodos = currentData.todos || [];
      const localNotes = currentData.notes || [];
      const localCategories = currentData.categories || [];
  
      // 上次成功同步的快照，作为三方合并基线：用于区分"远程删除"（丢弃）
      // 与"本地离线新增"（保留），避免未点保存的新增被云端拉取覆盖。
      // 优先用本标签页内存里的基线；只有页面刚加载时才读持久化的 LAST_SYNC。
      // 换了存储位置时旧基线不适用，退化为两方合并（保留本地独有项）。
      let lastSync: DataSchema | null = null;
      if (syncBaseRef.current) {
        if (syncBaseRef.current.key === key) lastSync = syncBaseRef.current.data;
      } else {
        try {
          const raw = localStorage.getItem(LAST_SYNC_KEY);
          if (raw) lastSync = JSON.parse(raw) as DataSchema;
        } catch { /* 基线损坏则退化为两方合并 */ }
      }
      syncBaseRef.current = { key, data: remoteData };
      localStorage.setItem(LAST_SYNC_KEY, JSON.stringify(remoteData));
      const baseTodoIds = lastSync ? new Set((lastSync.todos || []).map(t => t.id)) : undefined;
      const baseNoteIds = lastSync ? new Set((lastSync.notes || []).map(n => n.id)) : undefined;
  
      // api-server 对匿名访问省略 todos/notes：个人数据不可见，直接置空，不参与合并与差异判断
      // （否则登出后内存里的笔记会经合并写回本地缓存）。其它存储缺这两个键只表示还没有数据。
      const hidden = (field: 'todos' | 'notes') => cfg?.type === 'api-server' && !Array.isArray(remoteData[field]);
      const remoteCategories = remoteData.categories || [];
      const remoteTodos = remoteData.todos || [];
      const remoteNotes = remoteData.notes || [];
      const mergedCategories = mergeCategories(remoteCategories, localCategories, lastSync?.categories);
      const mergedTodos = hidden('todos') ? [] : mergeItems(remoteTodos, localTodos, undefined, baseTodoIds);
      const mergedNotes = hidden('notes') ? [] : mergeItems(remoteNotes, localNotes, undefined, baseNoteIds);
  
      const finalData: DataSchema = {
        ...remoteData,
        settings: { ...remoteData.settings },
        categories: mergedCategories,
        todos: mergedTodos,
        notes: mergedNotes,
      };
  
      if (!deepEqual(finalData, currentData)) {
        if (initialWallpapersRef.current.length > 0) {
          finalData.settings.wallpaperList = [...initialWallpapersRef.current];
        }
        const isEffectiveDifferent =
          JSON.stringify(mergedCategories) !== JSON.stringify(remoteCategories) ||
          JSON.stringify(mergedTodos) !== JSON.stringify(remoteTodos) ||
          JSON.stringify(mergedNotes) !== JSON.stringify(remoteNotes);
  
        if (isEffectiveDifferent) {
          toast.info("已合并云端数据，本地新增内容已保留 (请点击保存以同步到云端)");
        } else {
          toast.success("已从云端同步最新数据");
        }
  
        dataRef.current = finalData;
        setData(finalData);
        localStorage.setItem(LOCAL_DATA_KEY, JSON.stringify(finalData));
        if (isEffectiveDifferent) {
          setHasUnsavedChanges(true);
        }
      }
    }
    setAppliedRemoteData(remoteData);
  }, [remoteData, dataRef, getEffectiveConfig]);

  // ── React Query：保存到云端（含指数退避重试 + 最少 400ms 展示 spinner）──
  const [isSavingWithDelay, setIsSavingWithDelay] = useState(false);
  const { mutateAsync: saveMutateAsync, isPending: isMutationPending } = useMutation({
    mutationFn: (params: { newData: DataSchema; config: StorageConfig; version: number; metadata?: ApiServerSaveMetadata }) => {
      const { newData, config, metadata } = params;
      const pending = saveQueueRef.current.then(() => saveData({ data: newData, config, metadata, getAdapter }));
      saveQueueRef.current = pending.then(() => undefined, () => undefined);
      return pending;
    },
    retry: 3,
    retryDelay: (attemptIndex) => Math.min(1000 * 2 ** attemptIndex, 10000),
    onMutate: () => {
      setIsSavingWithDelay(true);
    },
    onSettled: () => {
      setTimeout(() => setIsSavingWithDelay(false), 400);
    },
    onSuccess: (result, variables) => {
      if (result) {
        syncBaseRef.current = { key: JSON.stringify(variables.config), data: variables.newData };
        localStorage.setItem(LAST_SYNC_KEY, JSON.stringify(variables.newData));
        if (variables.version !== versionRef.current) return;
        toast.success("同步成功！", {
          description: "云端更新可能受 CDN 缓存影响有 1-5 分钟延迟，请勿频繁刷新或重复保存。",
          duration: 5000,
        });
        dataRef.current = variables.newData;
        localStorage.setItem(LOCAL_DATA_KEY, JSON.stringify(variables.newData));
        setHasUnsavedChanges(false);
        setSyncError(false);
        setData(variables.newData);
        queryClient.invalidateQueries({ queryKey: ['navData'] });
        localStorage.setItem(LAST_SYNC_KEY, JSON.stringify(variables.newData));
      } else {
        if (variables.version !== versionRef.current) return;
        toast.error("同步失败 (已暂存到本地)", {
          description: "请检查网络连接或云端配置，稍后重试",
          duration: 4000,
        });
        setSyncError(true);
        setData(variables.newData);
        setHasUnsavedChanges(true);
      }
    },
    onError: (error, variables) => {
      if (variables.version !== versionRef.current) return;
      console.error("Save error", error);
      toast.error("保存时发生错误", {
        description: typeof error === 'object' && error !== null && 'message' in error
          ? (error.message as string) : "请检查网络或配置",
        duration: 4000,
      });
      setSyncError(true);
      setData(variables.newData);
      setHasUnsavedChanges(true);
    },
  });
  const isSaving = isMutationPending || isSavingWithDelay;

  // 已应用当前配置的快照才就绪；后台重新拉取失败时 React Query 保留上次数据，已应用的快照仍可用
  const isDataReady = isReady && deployMode !== 'unknown' && (!config ||
    (remoteData !== undefined && remoteData === appliedRemoteData && (config.type !== 'api-server' || !!remoteData)));

  // ── 公共 API：保存 ──
  const handleSave = useCallback(async (newData: DataSchema, onWallpaperUpdate?: (cfg: DataSchema) => void) => {
    const config = getEffectiveConfig();
    const remoteState = queryClient.getQueryState<DataSchema | null>(['navData', JSON.stringify(config)]);
    if (!isDataReady || (config && (remoteState?.data === undefined ||
      remoteState.data !== appliedRemoteData || (config.type === 'api-server' && !remoteState.data)))) {
      toast.error("数据尚未加载完成，请先检查存储配置");
      return false;
    }
    setSyncError(false);
    if (!config) {
      const snapshot = JSON.parse(JSON.stringify(newData)) as DataSchema;
      updateLocalAndState(snapshot);
      if (onWallpaperUpdate) onWallpaperUpdate(snapshot);
      toast.success("本地已更新 (未配置云端)");
      return true;
    }
    const snapshot = JSON.parse(JSON.stringify(newData)) as DataSchema;
    const version = ++versionRef.current;
    dataRef.current = snapshot;
    setData(snapshot);
    setHasUnsavedChanges(true);
    if (typeof window !== 'undefined') localStorage.setItem(LOCAL_DATA_KEY, JSON.stringify(snapshot));
    if (onWallpaperUpdate) onWallpaperUpdate(snapshot);
    const base = syncBaseRef.current;
    const previous = base && base.key === JSON.stringify(config) ? base.data : null;
    try {
      return await saveMutateAsync({ newData: snapshot, config, version, metadata: saveMetadata(previous, snapshot) });
    } catch {
      return false;
    }
  }, [getEffectiveConfig, isDataReady, appliedRemoteData, queryClient, saveMutateAsync, updateLocalAndState]);

  // ── 公共 API：链接拖拽排序 ──
  // folderPath 为空表示顶层 links；非空时沿文件夹 id 链定位目标层，只替换该层，避免覆盖顶层数据
  const handleLinkReorder = useCallback((categoryId: string, links: LinkItem[], folderPath: string[] = []) => {
    const newCategories = data.categories.map(cat => {
      if (cat.id !== categoryId) return cat;
      if (folderPath.length === 0) {
        return { ...cat, links, updatedAt: Date.now() };
      }
      const replaceAt = (items: LinkItem[], depth: number): LinkItem[] | null => {
        const idx = items.findIndex(i => i.id === folderPath[depth] && i.type === 'folder');
        if (idx === -1) return null;
        const folder = items[idx];
        const children = depth === folderPath.length - 1
          ? links
          : replaceAt(folder.children || [], depth + 1);
        if (children === null) return null;
        const next = items.slice();
        next[idx] = { ...folder, children };
        return next;
      };
      const updatedLinks = replaceAt(cat.links, 0);
      // 路径失效（文件夹已被删除/合并）时放弃本次排序，不做任何写入
      if (updatedLinks === null) return cat;
      return { ...cat, links: updatedLinks, updatedAt: Date.now() };
    });
    updateLocalAndState({ ...data, categories: newCategories });
  }, [data, updateLocalAndState]);

  const handleReorder = useCallback((newCategories: Category[]) => {
    updateLocalAndState({ ...data, categories: newCategories });
  }, [data, updateLocalAndState]);

  // ── 公共 API：待办/笔记 ──
  const handleTodosUpdate = useCallback((newTodos: Todo[]) => {
    updateLocalAndState({ ...data, todos: newTodos });
  }, [data, updateLocalAndState]);

  const handleNotesUpdate = useCallback((newNotes: Note[]) => {
    updateLocalAndState({ ...data, notes: newNotes });
  }, [data, updateLocalAndState]);

  // ── 公共 API：置顶链接 ──
  const handlePinLink = useCallback((link: LinkItem) => {
    if ((data.pinnedLinks || []).some(l => l.id === link.id)) return;
    updateLocalAndState({ ...data, pinnedLinks: [...(data.pinnedLinks || []), { ...link }] });
  }, [data, updateLocalAndState]);

  const handleUnpinLink = useCallback((linkId: string) => {
    updateLocalAndState({ ...data, pinnedLinks: (data.pinnedLinks || []).filter(l => l.id !== linkId) });
  }, [data, updateLocalAndState]);

  const handlePinnedReorder = useCallback((newPinned: LinkItem[]) => {
    updateLocalAndState({ ...data, pinnedLinks: newPinned });
  }, [data, updateLocalAndState]);

  const handleUpdatePinnedLink = useCallback((updated: LinkItem) => {
    updateLocalAndState({
      ...data,
      pinnedLinks: (data.pinnedLinks || []).map(l => l.id === updated.id ? updated : l),
    });
  }, [data, updateLocalAndState]);

  // ── 公共 API：壁纸上传 ──
  const uploadWallpaper = useCallback(async (file: File, onProgress?: (progress: number) => void): Promise<string> => {
    const config = getEffectiveConfig();
    if (!config) throw new Error("未配置存储，无法上传");

    const adapter = await getAdapter(config);
    if (!adapter || !adapter.uploadFile) {
      throw new Error("当前存储方式不支持文件上传");
    }

    onProgress?.(5);
    // 壁纸是全屏背景，不能复用图标的 128px 默认值
    const webpFile = await convertToWebP(file, 80, 1920);
    onProgress?.(15);

    return await adapter.uploadFile(webpFile, webpFile.name, (progress) => {
      onProgress?.(15 + (progress * 0.85));
    });
  }, [getAdapter, getEffectiveConfig]);

  const setDataVersioned = useCallback((action: SetStateAction<DataSchema>) => {
    const next = typeof action === 'function' ? action(dataRef.current) : action;
    versionRef.current++;
    dataRef.current = next;
    setData(next);
    setHasUnsavedChanges(true);
    if (typeof window !== 'undefined') localStorage.setItem(LOCAL_DATA_KEY, JSON.stringify(next));
  }, []);

  return {
    data,
    isReady,
    isDataReady,
    isSaving,
    hasUnsavedChanges,
    syncError,
    handleSave,
    handleReorder,
    handleLinkReorder,
    handleTodosUpdate,
    handleNotesUpdate,
    uploadWallpaper,
    setData: setDataVersioned,
    handlePinLink,
    handleUnpinLink,
    handlePinnedReorder,
    handleUpdatePinnedLink,
  };
}
