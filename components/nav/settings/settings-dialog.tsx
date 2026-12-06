"use client";

import { useState, useEffect, useRef, useCallback } from "react";
import { Settings, Loader2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
  DialogFooter,
} from "@/components/ui/dialog";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { DataSchema } from "@/lib/types";
import { deepEqual } from '@/lib/utils/common';
import { useStorageConfig } from "@/lib/hooks/use-storage-config";
import { useUIStore } from "@/lib/stores";

import { AddLinkTab } from "./add-link-tab";
import { ManageLinksTab } from "./manage-links-tab";
import { GeneralTab } from "./general-tab";
import { StorageTab } from "./storage-tab";

interface SettingsDialogProps {
  data: DataSchema;
  onSave: (newData: DataSchema) => Promise<boolean | void>;
  isSaving: boolean;
  dataReady: boolean;
  hasUnsavedChanges?: boolean;
  onRefreshWallpaper?: () => void;
  syncError?: boolean;
  uploadWallpaper: (file: File) => Promise<string>;
}

export function SettingsDialog({ data, onSave, isSaving, dataReady, hasUnsavedChanges, onRefreshWallpaper, syncError, uploadWallpaper }: SettingsDialogProps) {
  const { isSettingsOpen, setSettingsOpen } = useUIStore();
  const [localData, setLocalData] = useState<DataSchema>(data);
  const localDataRef = useRef(localData);
  const draftVersion = useRef(0);
  const [draftDirty, setDraftDirty] = useState(false);

  const updateLocalData = useCallback((action: React.SetStateAction<DataSchema>) => {
    const next = typeof action === 'function' ? action(localDataRef.current) : action;
    if (next === localDataRef.current) return false;
    draftVersion.current++;
    setDraftDirty(true);
    localDataRef.current = next;
    setLocalData(next);
    return true;
  }, []);

  const { config, setConfig: setStorageConfig } = useStorageConfig();
  const storageConfig = config || { type: 'github' as const };
  const target = JSON.stringify(config);
  const [draftMeta, setDraftMeta] = useState<{ base: DataSchema; target: string; known: DataSchema[]; stale: boolean } | null>(null);
  const [wasOpen, setWasOpen] = useState(isSettingsOpen);

  // Store 的打开边沿覆盖鼠标与快捷键；数据就绪后建立草稿。
  // 渲染期按前值调整 state，避免在 effect 中同步 setState 引发级联渲染。
  if (wasOpen !== isSettingsOpen) {
    setWasOpen(isSettingsOpen);
    setDraftMeta(null);
    setDraftDirty(false);
  } else if (isSettingsOpen && dataReady && (draftMeta?.base !== data || draftMeta.target !== target)) {
    if (!draftMeta || !draftDirty) {
      setLocalData(JSON.parse(JSON.stringify(data)) as DataSchema);
      setDraftMeta({ base: data, target, known: [data], stale: false });
    } else if (!draftMeta.stale) {
      setDraftMeta({ ...draftMeta, base: data, stale: draftMeta.target !== target || !draftMeta.known.some(snapshot => deepEqual(snapshot, data)) });
    }
  }
  // 关闭即作废在途保存的回调；ref 只在 effect 与事件中写入。
  useEffect(() => {
    if (!isSettingsOpen) draftVersion.current++;
  }, [isSettingsOpen]);
  useEffect(() => { localDataRef.current = localData; }, [localData]);

  const canSave = !!draftMeta && !draftMeta.stale && dataReady;
  const handleOpenChange = (isOpen: boolean) => setSettingsOpen(isOpen);
  const saveDraft = async (newData: DataSchema) => {
    if (!canSave) return false;
    const version = draftVersion.current;
    // 记下提交的快照指纹：保存后主数据回读的是自己的数据，不算快照变化
    setDraftMeta(meta => meta && !meta.known.some(snapshot => deepEqual(snapshot, newData)) ? { ...meta, known: [meta.base, newData] } : meta);
    const saved = (await onSave(newData)) !== false;
    if (saved && version === draftVersion.current) setDraftDirty(false);
    return saved;
  };

  const handleSave = async () => {
    if (!canSave || isSaving) return;
    const version = draftVersion.current;
    const current = localDataRef.current;
    const finalData = {
      ...current,
      settings: { ...current.settings, wallpaperList: current.settings.wallpaperList || [] }
    };
    if (await saveDraft(finalData) && version === draftVersion.current) {
      setSettingsOpen(false);
    }
  };
  const pendingChanges = hasUnsavedChanges || draftDirty;

  return (
    <Dialog open={isSettingsOpen} onOpenChange={handleOpenChange}>
      <DialogTrigger asChild>
        <Button variant="ghost" size="icon" className="fixed bottom-6 right-6 sm:bottom-4 sm:right-4 z-50 rounded-full text-white/80 hover:text-white hover:bg-white/10 shadow-lg backdrop-blur-sm">
          <Settings className="h-5 w-5" />
          {pendingChanges && !syncError && (
            <span className="absolute top-2 right-2 h-2 w-2 rounded-full bg-red-500 ring-2 ring-black/20" />
          )}
        </Button>
      </DialogTrigger>
      <DialogContent
        className="sm:max-w-[700px] h-[85vh] max-h-[800px] flex flex-col backdrop-blur-xl overflow-hidden"
        onPointerDownOutside={(e) => e.preventDefault()}
        onEscapeKeyDown={(e) => {
          // 行内编辑框里的 Esc 只取消编辑；Radix 在 document 捕获阶段监听，不拦会连设置一起关掉
          if ((e.target as HTMLElement | null)?.closest?.('[data-inline-edit]')) e.preventDefault();
        }}
        onKeyDown={(e) => {
          // 设置打开时 Ctrl/⌘+S 保存草稿；首页的全局快捷键此时跳过，不会保存主数据
          if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key.toLowerCase() === 's') {
            e.preventDefault();
            handleSave();
          }
        }}
      >
        <DialogHeader>
          <DialogTitle>设置</DialogTitle>
          <DialogDescription>管理导航内容与偏好。</DialogDescription>
        </DialogHeader>

        <Tabs defaultValue="add" className="flex-1 flex flex-col min-h-0">
          <TabsList className="grid w-full grid-cols-4 shrink-0">
            <TabsTrigger value="add">添加链接</TabsTrigger>
            <TabsTrigger value="manage">链接管理</TabsTrigger>
            <TabsTrigger value="general">外观设置</TabsTrigger>
            <TabsTrigger value="storage">云同步</TabsTrigger>
          </TabsList>

          {/* 草稿建立后各页保持挂载：dataReady 短暂翻转（保存后回读）不卸载，GeneralTab 的防抖保存不会丢 */}
          {draftMeta ? <>
            <TabsContent value="add" className="flex-1 flex flex-col min-h-0 data-[state=active]:flex">
               <AddLinkTab localData={localData} setLocalData={updateLocalData} storageConfig={storageConfig} />
            </TabsContent>

            <TabsContent value="manage" className="flex-1 flex flex-col min-h-0 data-[state=active]:flex">
               <ManageLinksTab localData={localData} setLocalData={updateLocalData} />
            </TabsContent>

            <TabsContent value="general" className="flex-1 flex flex-col min-h-0 data-[state=active]:flex">
               <GeneralTab
                  localData={localData}
                  setLocalData={updateLocalData}
                  onRefreshWallpaper={onRefreshWallpaper}
                  onSave={saveDraft}
                  uploadWallpaper={uploadWallpaper}
               />
            </TabsContent>
          </> : <TabsContent value="add" className="flex-1 flex items-center justify-center">
            <p role="status">正在加载云端数据…</p>
          </TabsContent>}

          <TabsContent value="storage" className="flex-1 flex flex-col min-h-0 data-[state=active]:flex">
             <StorageTab config={storageConfig} setConfig={setStorageConfig} localData={localData} setLocalData={updateLocalData} onSave={saveDraft} dataReady={canSave} />
          </TabsContent>
        </Tabs>

        <DialogFooter className="mt-2 shrink-0 flex-col sm:flex-row gap-2 sm:gap-0">
          {draftMeta?.stale && (
            <div role="alert" className="flex items-center justify-center sm:justify-start text-xs text-red-500 font-medium px-2">
              数据已在别处更新，当前修改无法保存，请关闭后重新打开设置
            </div>
          )}
          {pendingChanges && !syncError && (
            <div className="flex items-center justify-center sm:justify-start text-xs text-yellow-500 font-medium px-2">
              有设置未同步到云端
            </div>
          )}
          {syncError && (
            <div className="flex items-center justify-center sm:justify-start text-xs text-red-500 font-medium px-2">
              同步遇到错误，请检查网络
            </div>
          )}
          <Button onClick={handleSave} disabled={isSaving || !canSave} className="w-full sm:w-auto">
            {isSaving && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
            {syncError ? '同步失败' : (pendingChanges ? '保存并同步' : '保存')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
