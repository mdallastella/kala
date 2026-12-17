import { useCallback } from 'react';
import { errorMessage, get } from '../api/client';
import { useActions } from '../api/hooks';
import type { Task } from '../api/types';
import { useUi } from './ui';

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? '' : 's'}`;

/**
 * Closing and deleting tasks with their subtasks in mind: closing a parent with open subtasks
 * asks whether to close them too, closing a parent's last open subtask offers to close the
 * parent, and deleting a parent (which trashes its subtasks with it) asks first.
 */
export function useTaskFlows() {
  const ui = useUi();
  const actions = useActions();
  const { update, bulk } = actions;
  const fail = useCallback((e: unknown) => ui.notify(errorMessage(e)), [ui]);

  /** Offers to close the parents left with no open subtask. */
  const suggestParents = useCallback(
    async (closed: Task[]) => {
      const ids = new Set(closed.map((t) => t.id));
      const parents = [...new Set(closed.flatMap((t) => (t.parent && !t.parent.ended && !ids.has(t.parent.id) ? [t.parent.id] : [])))];
      for (const pid of parents) {
        const p = await get<Task>(`/tasks/${pid}`).catch(() => null);
        if (p && !p.ended_at && p.subtasks.open === 0) {
          ui.notify(`All subtasks of “${p.title}” are done`, {
            label: 'Close it',
            run: () => update.mutate({ id: p.id, closed: true }, { onError: fail }),
          });
        }
      }
    },
    [ui, update, fail],
  );

  const close = useCallback(
    async (ts: Task[]) => {
      const open = ts.filter((t) => !t.ended_at);
      if (!open.length) return;
      const subtasks = open.reduce((n, t) => n + t.subtasks.open, 0);
      let cascade = false;
      if (subtasks > 0) {
        const parents = open.filter((t) => t.subtasks.open > 0);
        const answer = await ui.choose({
          title: parents.length === 1 ? `Close “${parents[0].title}”?` : `Close ${plural(open.length, 'task')}?`,
          message: `${plural(subtasks, 'subtask')} ${subtasks === 1 ? 'is' : 'are'} still open.`,
          choices: [
            { value: 'parent', label: parents.length === 1 && open.length === 1 ? 'Close parent only' : 'Close parents only' },
            { value: 'all', label: 'Close all' },
          ],
        });
        if (!answer) return;
        cascade = answer === 'all';
      }
      const done = () => void suggestParents(open);
      if (open.length === 1) update.mutate({ id: open[0].id, closed: true, close_cascade: cascade }, { onSuccess: done, onError: fail });
      else bulk.mutate({ ids: open.map((t) => t.id), op: 'close', cascade }, { onSuccess: done, onError: fail });
    },
    [ui, update, bulk, fail, suggestParents],
  );

  /** Moves tasks (and their subtasks) to the trash, with undo. */
  const remove = useCallback(
    async (ts: Task[], onDone?: () => void) => {
      if (!ts.length) return;
      const ids = ts.map((t) => t.id);
      const subtasks = ts.filter((t) => t.parent_id == null || !ids.includes(t.parent_id)).reduce((n, t) => n + t.subtasks.total, 0);
      if (subtasks > 0) {
        const ok = await ui.confirm({
          title: ts.length === 1 ? `Delete “${ts[0].title}” and its ${plural(subtasks, 'subtask')}?` : `Delete ${plural(ts.length, 'task')} and ${plural(subtasks, 'subtask')}?`,
          message: 'Subtasks go to the trash with their parent, and come back when it is restored.',
        });
        if (!ok) return;
      }
      bulk.mutate(
        { ids, op: 'delete' },
        {
          onSuccess: () => {
            onDone?.();
            ui.notify(ids.length === 1 ? `Deleted “${ts[0].title}”` : `Deleted ${ids.length} tasks`, {
              label: 'Undo',
              run: () => bulk.mutate({ ids, op: 'restore' }, { onError: fail }),
            });
          },
          onError: fail,
        },
      );
    },
    [ui, bulk, fail],
  );

  /** Makes tasks subtasks of parent, or top-level when parent is null. */
  const reparent = useCallback(
    async (ids: number[], parent: Task | null) => {
      const moving = ids.filter((id) => id !== parent?.id);
      try {
        for (const id of moving) await update.mutateAsync({ id, parent_id: parent ? parent.id : null });
        if (moving.length)
          ui.notify(parent ? `Moved ${plural(moving.length, 'task')} under “${parent.title}”` : `Moved ${plural(moving.length, 'task')} to the top level`);
      } catch (e) {
        fail(e);
      }
    },
    [ui, update, fail],
  );

  return { close, remove, reparent };
}
