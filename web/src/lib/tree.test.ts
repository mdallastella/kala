import { describe, expect, it } from 'vitest';
import type { Task } from '../api/types';
import { additionalSubtasks, buildTree, reparentError } from './tree';

const task = (id: number, parent: number | null = null, total = 0): Task => ({
  id,
  title: `t${id}`,
  notes: '',
  tags: [],
  due_date: null,
  remind_at: null,
  reminded_at: null,
  ended_at: null,
  created_at: '',
  updated_at: '',
  running_since: null,
  tracked_seconds: 0,
  last_tracked_at: null,
  parent_id: parent,
  parent: parent != null ? { id: parent, title: `t${parent}`, ended: false } : undefined,
  blocks: [],
  blocked_by: [],
  blocked: false,
  subtasks: { open: total, total },
  subtasks_tracked_seconds: 0,
});

const shape = (rows: ReturnType<typeof buildTree>) => rows.map((r) => `${'  '.repeat(r.depth)}${r.task.id}${r.outsideParent ? `^${r.outsideParent.id}` : ''}`);

describe('buildTree', () => {
  it('nests listed subtasks under their parent in list order', () => {
    // 3 is listed before its parent 1; it still goes under it.
    const rows = buildTree([task(3, 1), task(1, null, 2), task(2), task(4, 1)], new Set());
    expect(shape(rows)).toEqual(['1', '  3', '  4', '2']);
    expect(rows[0].children).toBe(2);
  });
  it('keeps a subtask whose parent is not listed at the top with a hint', () => {
    expect(shape(buildTree([task(5, 9), task(6)], new Set()))).toEqual(['5^9', '6']);
  });
  it('hides the subtasks of a collapsed parent', () => {
    const rows = buildTree([task(1, null, 1), task(2, 1)], new Set([1]));
    expect(shape(rows)).toEqual(['1']);
    expect(rows[0].children).toBe(1);
  });
});

describe('reparentError', () => {
  it('enforces one level', () => {
    expect(reparentError(task(1), [task(2)])).toBeNull();
    expect(reparentError(task(1, 7), [task(2)])).toMatch(/is a subtask/);
    expect(reparentError(task(1), [task(2, null, 3)])).toMatch(/has subtasks/);
  });
});

it('only prompts for open subtasks outside the selection', () => {
  const parent = task(1, null, 2);
  expect(additionalSubtasks([parent, task(2, 1)])).toBe(1);
  expect(additionalSubtasks([parent, task(2, 1), task(3, 1)])).toBe(0);
  expect(additionalSubtasks([task(2, 1)])).toBe(0);
});
