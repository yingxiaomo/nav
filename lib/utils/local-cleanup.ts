/**
 * 登出时的敏感本地数据清理。
 *
 * 这些 localStorage 键分散在多个模块（use-nav-data 等），
 * 共享浏览器场景下登出（无论从首页还是 /admin）都应整体清除，
 * 防止下一位使用者读取上一会话的明文笔记/待办。
 */
const SENSITIVE_KEYS = [
  "clean-nav-local-data", // 本地数据缓存（use-nav-data）
  "clean-nav-sync-data", // 云同步三方合并基线（use-nav-data）
  "clean-nav-ai-conversations", // 历史版本 AI 面板遗留数据，登出时清除
] as const;

export const API_DRAFT_KEY = 'clean-nav-api-draft';

export function clearSensitiveLocalData(): void {
  for (const key of SENSITIVE_KEYS) {
    localStorage.removeItem(key);
  }
  try {
    for (let i = sessionStorage.length - 1; i >= 0; i--) {
      const key = sessionStorage.key(i);
      if (key && (key === API_DRAFT_KEY || key.startsWith(`${API_DRAFT_KEY}:`))) sessionStorage.removeItem(key);
    }
  } catch { /* 存储不可用 */ }
}
