import { describe, expect, it } from 'vitest';
import { metricStr, uptimeStr } from '../monitor';

describe('monitor 指标格式化', () => {
  it('把后端的 -1 不支持哨兵值显示为 —', () => {
    expect(uptimeStr(-1)).toBe('—');
    expect(metricStr(-1, '%')).toBe('—');
    expect(metricStr(undefined, '核')).toBe('—');
  });

  it('正常值保持原有格式', () => {
    expect(uptimeStr(90061)).toBe('1天1时1分1秒');
    expect(metricStr(0, '%')).toBe('0%');
    expect(metricStr(8, ' 核')).toBe('8 核');
  });
});
