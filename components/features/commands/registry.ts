// 命令定义 + 注册表（策略模式）
// 新命令在这里注册即可，无需改路由逻辑

export interface ExecutionContext {
  setGroups: (groups: { label: string; items: GroupItem[] }[]) => void;
  setLoading: (loading: boolean) => void;
  closePalette: () => void;
  /** 面板关闭时中止；长连接请求（如日志流）必须监听，否则连接会一直挂着 */
  signal?: AbortSignal;
}

export interface DeviceAlias {
  name: string;
  host?: string;
  type: string;
  user?: string;
  pass?: string;
}

export interface GroupItem {
  id: string;
  title: string;
  description?: string;
  url?: string;
  prefix?: string;
  action?: string;
  dockerName?: string;
  alias?: DeviceAlias;
  /** 选中时直接以这些参数执行 prefix 对应的命令 */
  args?: string[];
  /** 多行内容（AI 回答、日志）按原样换行显示，不截断成单行 */
  multiline?: boolean;
}

export interface CommandDef {
  prefix: string;
  label: string;
  description: string;
}

export type CommandHandler = (args: string[], ctx: ExecutionContext) => Promise<void>;

const handlers = new Map<string, { def: CommandDef; handler: CommandHandler }>();

export function registerCommand(def: CommandDef, handler: CommandHandler) {
  handlers.set(def.prefix, { def, handler });
}

export function getCommand(prefix: string) {
  return handlers.get(prefix);
}

export function getAllCommands(): CommandDef[] {
  return Array.from(handlers.values()).map(h => h.def);
}

export function getMatching(prefix: string): CommandDef[] {
  return getAllCommands().filter(c => c.prefix.startsWith(prefix));
}
