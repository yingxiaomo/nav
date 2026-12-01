/**
 * 数据合并工具（纯函数，无 React 依赖）
 */
import type { Category, LinkItem } from '../types/types';

/**
 * 合并两个数组。
 *
 * 相同 id 两边都有 → 按 updatedAt 取较新版本（相同则可选 nestedMergeFn）。
 *
 * 本地有、远程没有的条目如何处理取决于 `baseIds`（上次成功同步时的 id 集合）：
 *   - 不传 baseIds（无同步基线）→ 保留本地独有项。
 *     （历史行为是"信任远程，丢弃本地独有"——这会让 Docker 模式下用户
 *      刚编辑、尚未点保存的内容在刷新时被远程旧数据覆盖丢失；
 *      对个人导航应用，复活远比丢失安全）
 *   - 传 baseIds → 三方合并：
 *       · 基线里也有该 id → 说明远程把它删了 → 丢弃；
 *       · 基线里没有该 id → 说明是本地新增（尚未同步）→ 保留，避免离线新增被覆盖丢失。
 */
export function mergeItems<T extends { id: string; updatedAt?: number }>(
  remoteItems: T[] = [],
  localItems: T[] = [],
  nestedMergeFn?: (remoteItem: T, localItem: T) => T,
  baseIds?: Set<string>
): T[] {
  const merged = [...remoteItems];
  const remoteMap = new Map(remoteItems.map(i => [i.id, i]));

  for (const localItem of localItems) {
    const remoteItem = remoteMap.get(localItem.id);
    if (remoteItem) {
      // 两边都有 → 按 updatedAt 取新版本
      const localTime = localItem.updatedAt || 0;
      const remoteTime = remoteItem.updatedAt || 0;

      let updatedItem = remoteItem;
      if (localTime > remoteTime) {
        updatedItem = localItem;
      } else if (nestedMergeFn) {
        updatedItem = nestedMergeFn(remoteItem, localItem);
      }

      const index = merged.findIndex(i => i.id === localItem.id);
      if (index !== -1) {
        merged[index] = updatedItem;
      }
    } else if (!baseIds || !baseIds.has(localItem.id)) {
      // 本地有、远程没有：无基线时保留（安全默认）；有基线且不在基线中 → 本地新增，保留
      merged.push(localItem);
    }
    // 否则：本地有、远程没有、但基线里有 → 远程已删除，丢弃
  }
  return merged;
}

/** 收集一层链接的 id（顶层即可：文件夹整体按 updatedAt 替换，无需展开子项）。 */
function topLevelIds(cats: Category[]): Map<string, Set<string>> {
  const map = new Map<string, Set<string>>();
  for (const c of cats) {
    map.set(c.id, new Set((c.links || []).map(l => l.id)));
  }
  return map;
}

/**
 * 合并分类（包含分类内的链接合并）。
 * `base` 为上次成功同步的分类快照，用于区分"远程删除"与"本地新增"。
 */
export function mergeCategories(
  remoteCats: Category[],
  localCats: Category[],
  base?: Category[]
): Category[] {
  const baseCatIds = base ? new Set(base.map(c => c.id)) : undefined;
  const baseLinkIds = base ? topLevelIds(base) : undefined;

  const mergeCategoryLinks = (remoteCat: Category, localCat: Category): Category => {
    const mergedLinks = mergeItems(
      remoteCat.links,
      localCat.links,
      undefined,
      baseLinkIds?.get(remoteCat.id)
    );
    return { ...remoteCat, links: mergedLinks };
  };

  return dedupeLinks(mergeItems(remoteCats, localCats, mergeCategoryLinks, baseCatIds), localCats);
}

/**
 * 移动链接不更新时间戳，合并会让同一 id 同时留在旧位置（远端版本）和新位置（本地版本）。
 * 对整棵树按链接 id 去重：保留本地所在的那一层，本地没有该 id 时保留第一次出现的位置。
 */
function dedupeLinks(cats: Category[], localCats: Category[]): Category[] {
  const parentsOf = (list: Category[]) => {
    const parents = new Map<string, string[]>();
    const walk = (items: LinkItem[], parent: string) => items.forEach(item => {
      parents.set(item.id, [...(parents.get(item.id) || []), parent]);
      if (item.children) walk(item.children, `f:${item.id}`);
    });
    list.forEach(c => walk(c.links || [], `c:${c.id}`));
    return parents;
  };
  const merged = parentsOf(cats);
  if ([...merged.values()].every(p => p.length === 1)) return cats;
  const local = parentsOf(localCats);
  const keeper = new Map([...merged].map(([id, parents]) => {
    const own = local.get(id)?.[0];
    return [id, own && parents.includes(own) ? own : parents[0]] as const;
  }));
  const seen = new Set<string>();
  const prune = (items: LinkItem[], parent: string): LinkItem[] => items.flatMap(item => {
    if (seen.has(item.id) || keeper.get(item.id) !== parent) return [];
    seen.add(item.id);
    return [item.children ? { ...item, children: prune(item.children, `f:${item.id}`) } : item];
  });
  return cats.map(c => ({ ...c, links: prune(c.links || [], `c:${c.id}`) }));
}
