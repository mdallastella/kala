import type { Task, TaskRef } from '../api/types';

/** A row of the nested task list. */
export interface TreeRow {
  task: Task;
  /** 1 for a subtask shown under its parent. */
  depth: 0 | 1;
  /** Subtasks of this task in the list (shown or collapsed). */
  children: number;
  /** The parent of a subtask whose parent is not in the list. */
  outsideParent?: TaskRef;
}

/**
 * Nests the filtered tasks one level deep, keeping the list's order: a subtask whose parent is in
 * the list follows it (unless the parent is collapsed); one whose parent is not stays at the top
 * level with a hint. Subtasks that do not match the filter are not pulled in.
 */
export function buildTree(tasks: Task[], collapsed: ReadonlySet<number>): TreeRow[] {
  const listed = new Set(tasks.map((t) => t.id));
  const children = new Map<number, Task[]>();
  for (const t of tasks) {
    if (t.parent_id != null && listed.has(t.parent_id)) {
      const list = children.get(t.parent_id) ?? [];
      list.push(t);
      children.set(t.parent_id, list);
    }
  }
  const rows: TreeRow[] = [];
  for (const t of tasks) {
    if (t.parent_id != null && listed.has(t.parent_id)) continue;
    const kids = children.get(t.id) ?? [];
    rows.push({ task: t, depth: 0, children: kids.length, outsideParent: t.parent_id != null ? t.parent : undefined });
    if (!collapsed.has(t.id)) for (const c of kids) rows.push({ task: c, depth: 1, children: 0 });
  }
  return rows;
}

const COLLAPSED_KEY = 'kala.collapsed';

export function loadCollapsed(): Set<number> {
  try {
    const v: unknown = JSON.parse(localStorage.getItem(COLLAPSED_KEY) ?? '[]');
    return new Set(Array.isArray(v) ? v.filter((x): x is number => typeof x === 'number') : []);
  } catch {
    return new Set();
  }
}

export function saveCollapsed(s: ReadonlySet<number>) {
  localStorage.setItem(COLLAPSED_KEY, JSON.stringify([...s]));
}

/**
 * Why dropping tasks onto target can't make them its subtasks, or null when it can. Subtasks are
 * one level deep: a subtask can't take subtasks and a task with subtasks can't become one.
 */
export function reparentError(target: Task, dragged: Task[]): string | null {
  if (target.parent_id != null) return `“${target.title}” is a subtask, and subtasks can’t have subtasks`;
  const parent = dragged.find((t) => t.subtasks.total > 0);
  if (parent) return `“${parent.title}” has subtasks, so it can’t become a subtask`;
  return null;
}

/** Counts open subtasks that cascading would add to the selected open tasks. */
export function additionalSubtasks(open: Task[]): number {
  const ids = new Set(open.map((t) => t.id));
  return open.reduce((n, t) => n + t.subtasks.open - (t.parent_id != null && ids.has(t.parent_id) ? 1 : 0), 0);
}
