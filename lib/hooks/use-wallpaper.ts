"use client";

import { useState, useCallback, useEffect, useRef } from "react";
import { DataSchema } from "../types/types";

export function useWallpaper(initialWallpapers: string[], data: DataSchema) {
  const getInitialWallpaper = useCallback((data: DataSchema): string => {
    if (data.settings.wallpaperType === 'local' && initialWallpapers.length > 0) {
      return initialWallpapers[Math.floor(Math.random() * initialWallpapers.length)];
    }
    if (data.settings.wallpaperType !== 'local' && data.settings.wallpaper) {
        return data.settings.wallpaper;
    }
    return "";
  }, [initialWallpapers]);

  const [currentWallpaper, setCurrentWallpaper] = useState(() => getInitialWallpaper(data));
  const [imgLoaded, setImgLoaded] = useState(true);
  const [isLoading, setIsLoading] = useState(false);

  const preloadWallpaper = useCallback((url: string) => {
    if (!url) return Promise.resolve();

    let cancelled = false;
    return new Promise<void>((resolve, reject) => {
      const img = new Image();
      img.src = url;
      img.onload = () => { if (!cancelled) resolve(); else resolve(); };
      img.onerror = () => { if (!cancelled) resolve(); else reject(new Error('Image load failed')); };
      return () => { cancelled = true; img.src = ''; };
    });
  }, []);

  const initWallpaper = useCallback((cfg: DataSchema) => {
    const { wallpaperType, wallpaper, wallpaperList } = cfg.settings;

    let newWallpaper: string = "";
    if (wallpaperType === 'local') {
      const list = (initialWallpapers.length > 0) ? initialWallpapers : wallpaperList;
      if (list && list.length > 0) {
        newWallpaper = list[Math.floor(Math.random() * list.length)];
      }
    } else if (wallpaperType === 'bing') {
      newWallpaper = `https://bing.img.run/1920x1080.php?t=${new Date().getTime()}`;
    } else {
      newWallpaper = wallpaper;
    }

    if (newWallpaper) {
      if (initialWallpapers.includes(newWallpaper)) {
        setCurrentWallpaper(newWallpaper);
        setImgLoaded(true);
        setIsLoading(false);
      } else {
        setIsLoading(true);
        setImgLoaded(false);
        preloadWallpaper(newWallpaper)
          .then(() => { setCurrentWallpaper(newWallpaper); setImgLoaded(true); })
          .catch(() => { setCurrentWallpaper(newWallpaper); setImgLoaded(true); })
          .finally(() => { setIsLoading(false); });
      }
    } else {
      setCurrentWallpaper("");
      setImgLoaded(true);
      setIsLoading(false);
    }
  }, [initialWallpapers, preloadWallpaper]);

  // 首屏壁纸按默认数据挑选：数据加载完成或壁纸设置变化后重新应用一次。
  // 只比较壁纸相关字段，local 模式不会因为其它数据变化反复随机换图
  const { wallpaperType, wallpaper, wallpaperList } = data.settings;
  const wallpaperKey = JSON.stringify([wallpaperType, wallpaper, wallpaperList]);
  const appliedKeyRef = useRef(wallpaperKey);
  useEffect(() => {
    if (appliedKeyRef.current === wallpaperKey) return;
    appliedKeyRef.current = wallpaperKey;
    initWallpaper(data);
  }, [wallpaperKey, data, initWallpaper]);

  const handleWallpaperChange = useCallback((newWallpaper: string) => {
    if (!newWallpaper) {
      setCurrentWallpaper("");
      setImgLoaded(true);
      setIsLoading(false);
      return;
    }
    if (initialWallpapers.includes(newWallpaper)) {
      setCurrentWallpaper(newWallpaper);
      setImgLoaded(true);
      setIsLoading(false);
    } else {
      setIsLoading(true);
      setImgLoaded(false);
      preloadWallpaper(newWallpaper)
        .then(() => { setCurrentWallpaper(newWallpaper); setImgLoaded(true); })
        .catch(() => { setCurrentWallpaper(newWallpaper); setImgLoaded(true); })
        .finally(() => { setIsLoading(false); });
    }
  }, [initialWallpapers, preloadWallpaper]);

  return {
    currentWallpaper,
    imgLoaded,
    isLoading,
    initWallpaper,
    setCurrentWallpaper: handleWallpaperChange,
  };
}
