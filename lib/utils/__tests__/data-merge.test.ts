import { describe, it, expect } from "vitest";
import { mergeItems, mergeCategories } from "../data-merge";
import type { Category, LinkItem } from "../../types/types";

describe("mergeCategories 去重", () => {
  const L: LinkItem = { id: "L", title: "Link", url: "https://l.test" };
  const ids = (cats: Category[]) => {
    const walk = (items: LinkItem[], at: string): string[] =>
      items.flatMap(i => [`${at}/${i.id}`, ...walk(i.children || [], `${at}/${i.id}`)]);
    return cats.flatMap(c => walk(c.links, c.id));
  };

  it("未保存的跨分类移动合并后只保留本地位置", () => {
    const remote: Category[] = [{ id: "A", title: "A", links: [L] }, { id: "B", title: "B", links: [] }];
    const local: Category[] = [{ id: "A", title: "A", links: [] }, { id: "B", title: "B", links: [L] }];
    expect(ids(mergeCategories(remote, local, structuredClone(remote)))).toEqual(["B/L"]);
  });

  it("移入文件夹后合并不再在顶层留一份", () => {
    const F: LinkItem = { id: "F", title: "F", url: "", type: "folder", updatedAt: 1, children: [] };
    const remote: Category[] = [{ id: "A", title: "A", updatedAt: 1, links: [{ ...L, updatedAt: 1 }, F] }];
    const local: Category[] = [{ id: "A", title: "A", updatedAt: 1, links: [{ ...F, updatedAt: 5, children: [{ ...L, updatedAt: 5 }] }] }];
    expect(ids(mergeCategories(remote, local, structuredClone(remote)))).toEqual(["A/F", "A/F/L"]);
  });

  it("本地没有的重复 id 保留第一次出现的位置", () => {
    const remote: Category[] = [{ id: "A", title: "A", links: [L] }, { id: "B", title: "B", links: [L] }];
    expect(ids(mergeCategories(remote, []))).toEqual(["A/L"]);
  });
});

describe("mergeItems", () => {
  it("远程为空、无基线时保留本地独有项（防刷新丢数据）", () => {
    const local = [{ id: "1", title: "a", url: "https://a.com" }];
    expect(mergeItems([], local)).toEqual(local);
  });

  it("本地有空但远程有内容时取远程", () => {
    const remote = [{ id: "1", title: "remote", url: "https://r.com" }];
    expect(mergeItems(remote, [])).toEqual(remote);
  });

  it("相同 id 本地更新更晚时取本地版本", () => {
    const remote = [{ id: "1", title: "旧", url: "https://r.com", updatedAt: 100 }];
    const local = [{ id: "1", title: "新", url: "https://r.com", updatedAt: 200 }];
    const result = mergeItems(remote, local);
    expect(result[0].title).toBe("新");
  });

  it("相同 id 远程更新更晚时取远程版本", () => {
    const remote = [{ id: "1", title: "新", url: "https://r.com", updatedAt: 200 }];
    const local = [{ id: "1", title: "旧", url: "https://r.com", updatedAt: 100 }];
    const result = mergeItems(remote, local);
    expect(result[0].title).toBe("新");
  });

  it("无 updatedAt 时默认为 0，视为远程新", () => {
    const remote = [{ id: "1", title: "远程", url: "https://r.com" }];
    const local = [{ id: "1", title: "本地", url: "https://l.com" }];
    const result = mergeItems(remote, local);
    expect(result[0].title).toBe("远程");
  });

  it("无基线时本地独有条目保留（安全默认：不丢用户内容）", () => {
    const remote = [{ id: "1", title: "a", url: "https://a.com" }];
    const local = [{ id: "2", title: "b", url: "https://b.com" }];
    expect(mergeItems(remote, local)).toHaveLength(2);
  });

  it("有基线且基线包含该 id：远程删除生效（丢弃本地）", () => {
    const remote = [{ id: "1", title: "a", url: "https://a.com" }];
    const local = [{ id: "2", title: "b", url: "https://b.com" }];
    const result = mergeItems(remote, local, undefined, new Set(["2"]));
    expect(result).toHaveLength(1);
    expect(result[0].id).toBe("1");
  });

  it("三方合并：本地新增（不在基线）应保留", () => {
    const remote = [{ id: "1", title: "a", url: "https://a.com" }];
    const local = [
      { id: "1", title: "a", url: "https://a.com" },
      { id: "2", title: "本地新增", url: "https://b.com" },
    ];
    const base = new Set(["1"]); // 基线只有 1，2 是本地离线新增
    const result = mergeItems(remote, local, undefined, base);
    expect(result).toHaveLength(2);
    expect(result.find(i => i.id === "2")?.title).toBe("本地新增");
  });

  it("三方合并：远程删除（在基线、远程已无）应丢弃", () => {
    const remote = [{ id: "1", title: "a", url: "https://a.com" }];
    const local = [
      { id: "1", title: "a", url: "https://a.com" },
      { id: "2", title: "已被远程删除", url: "https://b.com" },
    ];
    const base = new Set(["1", "2"]); // 基线有 2，远程现在没有 → 远程删了
    const result = mergeItems(remote, local, undefined, base);
    expect(result).toHaveLength(1);
    expect(result[0].id).toBe("1");
  });

  it("当时间相同时调用 nestedMergeFn", () => {
    const remote = [{ id: "1", title: "r", url: "https://r.com", updatedAt: 100, children: [{ id: "c1", title: "rc", url: "https://rc.com" }] }];
    const local = [{ id: "1", title: "r", url: "https://r.com", updatedAt: 100, children: [{ id: "c1", title: "lc", url: "https://lc.com" }] }];
    const result = mergeItems(remote, local, (r, l) => ({
      ...r,
      children: mergeItems(r.children || [], l.children || []),
    }));
    // 远程优先，所以取远程的子项
    expect((result[0] as LinkItem).children?.[0].title).toBe("rc");
  });
});

describe("mergeCategories", () => {
  it("应合并分类内的链接", () => {
    const remote: Category[] = [{
      id: "cat1", title: "分类", links: [
        { id: "link1", title: "远程链接", url: "https://r.com", updatedAt: 100 },
      ],
    }];
    const local: Category[] = [{
      id: "cat1", title: "分类", links: [
        { id: "link1", title: "本地链接", url: "https://l.com", updatedAt: 200 },
      ],
    }];
    const result = mergeCategories(remote, local);
    expect(result[0].links[0].title).toBe("本地链接");
  });

  it("本地新增分类（远程无、无基线）应保留", () => {
    const remote: Category[] = [{ id: "cat1", title: "远程分类", links: [] }];
    const local: Category[] = [{ id: "cat2", title: "本地分类", links: [] }];
    expect(mergeCategories(remote, local)).toHaveLength(2);
  });

  it("三方合并：本地新增分类（不在基线）应保留", () => {
    const remote: Category[] = [{ id: "cat1", title: "远程分类", links: [] }];
    const local: Category[] = [
      { id: "cat1", title: "远程分类", links: [] },
      { id: "cat2", title: "本地新增分类", links: [] },
    ];
    const base: Category[] = [{ id: "cat1", title: "远程分类", links: [] }];
    const result = mergeCategories(remote, local, base);
    expect(result).toHaveLength(2);
    expect(result.find(c => c.id === "cat2")?.title).toBe("本地新增分类");
  });

  it("三方合并：分类内本地新增链接（不在基线）应保留", () => {
    const remote: Category[] = [{ id: "cat1", title: "分类", links: [
      { id: "l1", title: "远程链接", url: "https://r.com" },
    ]}];
    const local: Category[] = [{ id: "cat1", title: "分类", links: [
      { id: "l1", title: "远程链接", url: "https://r.com" },
      { id: "l2", title: "本地新增链接", url: "https://l.com" },
    ]}];
    const base: Category[] = [{ id: "cat1", title: "分类", links: [
      { id: "l1", title: "远程链接", url: "https://r.com" },
    ]}];
    const result = mergeCategories(remote, local, base);
    expect(result[0].links).toHaveLength(2);
    expect(result[0].links.find(l => l.id === "l2")?.title).toBe("本地新增链接");
  });

  it("两边分类都为空时应返回空数组", () => {
    expect(mergeCategories([], [])).toEqual([]);
  });

  it("远程分类有序时应保持顺序", () => {
    const remote: Category[] = [
      { id: "c1", title: "A", links: [] },
      { id: "c2", title: "B", links: [] },
    ];
    const result = mergeCategories(remote, []);
    expect(result[0].id).toBe("c1");
    expect(result[1].id).toBe("c2");
  });

  it("分类内链接全部为空时应保留空分类", () => {
    const remote: Category[] = [{ id: "c1", title: "空分类", links: [] }];
    const result = mergeCategories(remote, []);
    expect(result).toHaveLength(1);
    expect(result[0].links).toEqual([]);
  });

  it("应合并包含嵌套文件夹的链接（按 updatedAt 取最新版本）", () => {
    const remote: Category[] = [{
      id: "cat1", title: "Dev", links: [
        { id: "f1", title: "Frontend", url: "", type: "folder", updatedAt: 100, children: [
          { id: "l1", title: "React", url: "https://react.dev", updatedAt: 100 },
        ]},
        { id: "l2", title: "GitHub", url: "https://github.com", updatedAt: 100 },
      ],
    }];
    const local: Category[] = [{
      id: "cat1", title: "Dev", links: [
        { id: "f1", title: "前端", url: "", type: "folder", updatedAt: 200, children: [
          { id: "l1", title: "React 中文", url: "https://react.cn", updatedAt: 200 },
        ]},
      ],
    }];
    const result = mergeCategories(remote, local);
    // 本地 folder 更新更晚 → 整个 folder 被本地版本替换
    const folder = result[0].links.find(l => l.id === "f1")!;
    expect(folder.title).toBe("前端");
    // 远程独有的链接（GitHub）应该保留
    expect(result[0].links.find(l => l.id === "l2")).toBeDefined();
  });

  it("远程分类顺序变更应在合并后保持", () => {
    const remote: Category[] = [
      { id: "c1", title: "C", links: [{ id: "l1", title: "L1", url: "https://a.com" }] },
      { id: "c2", title: "A", links: [] },
    ];
    const local: Category[] = [
      { id: "c1", title: "C", links: [{ id: "l1", title: "L1", url: "https://a.com", updatedAt: 99 }] },
    ];
    const result = mergeCategories(remote, local);
    expect(result[0].id).toBe("c1");
    expect(result[1].id).toBe("c2");
  });

  it("Todos 无基线时保留本地新增（防刷新丢失）", () => {
    const remote = [{ id: "t1", text: "Do this", completed: false, createdAt: 100 }];
    const local = [{ id: "t2", text: "Local only", completed: false, createdAt: 200 }];
    const result = mergeItems(remote, local);
    expect(result).toHaveLength(2);
  });
});
