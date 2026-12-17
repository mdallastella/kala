import { Alert, Box, Chip, List, Typography } from '@mui/material';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useCurrentQuery } from '../lib/useCurrentQuery';
import { useSearchParams } from 'react-router';
import { errorMessage } from '../api/client';
import { useActions, useNamespaces, useTasks } from '../api/hooks';
import type { Task } from '../api/types';
import { TaskDetail } from '../components/TaskDetail';
import { TaskRow } from '../components/TaskRow';
import { useTaskFlows } from '../components/taskFlows';
import { useNow } from '../components/TimerStrip';
import { useUi } from '../components/ui';
import { useHotkeys, type Binding } from '../keys/hotkeys';
import { dragTasks, useTaskDrop } from '../lib/dnd';
import { buildTree, loadCollapsed, reparentError, saveCollapsed } from '../lib/tree';
import { namespaceValues, statusOf } from '../lib/tags';
import { usePageTitle } from '../lib/usePageTitle';

interface Props {
  /** Fixed filter, used instead of the URL's (the home page embeds the list). */
  query?: string;
  title?: string;
}

export function TasksPage({ query, title = 'Tasks' }: Props) {
  const [params, setParams] = useSearchParams();
  const current = useCurrentQuery();
  const q = query ?? current.q;
  const ready = query != null || current.ready;
  const ui = useUi();
  const taskId = Number(params.get('task')) || null;
  // The home page embeds this list and sets its own title.
  usePageTitle(query == null ? q || undefined : null, 'Tasks');

  const { data: all = [], error, isPending } = useTasks(ready ? q : undefined);
  const { data: nss } = useNamespaces();
  const actions = useActions();
  const flows = useTaskFlows();
  const now = useNow();

  // Subtasks nest under their parent; collapsed parents are remembered.
  const [collapsed, setCollapsed] = useState<Set<number>>(loadCollapsed);
  const setCollapsedOf = (id: number, value: boolean) =>
    setCollapsed((c) => {
      if (c.has(id) === value) return c;
      const n = new Set(c);
      if (value) n.add(id);
      else n.delete(id);
      saveCollapsed(n);
      return n;
    });
  const rows = useMemo(() => buildTree(all, collapsed), [all, collapsed]);
  // Navigation and selection follow the visible rows.
  const tasks = useMemo(() => rows.map((r) => r.task), [rows]);
  const [dragging, setDragging] = useState(false);
  const topLevel = useTaskDrop((ids) => {
    setDragging(false);
    void flows.reparent(ids.filter((id) => all.find((t) => t.id === id)?.parent_id != null), null);
  }, dragging);

  // Focus follows a task id; when that task leaves the list (closed,
  // deleted) it falls back to the row at the last known position.
  const [focusState, setFocusState] = useState<{ id: number | null; index: number }>({ id: null, index: 0 });
  const [selection, setSelection] = useState<Set<number>>(new Set());
  const [anchor, setAnchor] = useState<number | null>(null);
  const [focusTitle, setFocusTitle] = useState(0);
  const listRef = useRef<HTMLUListElement>(null);

  // Changing the filter clears the selection.
  const [selectionQuery, setSelectionQuery] = useState(q);
  if (selectionQuery !== q) {
    setSelectionQuery(q);
    setSelection(new Set());
  }

  let index = tasks.findIndex((t) => t.id === focusState.id);
  if (index < 0) index = Math.min(focusState.index, tasks.length - 1);
  const focused: Task | undefined = tasks[index];
  const setFocusId = (id: number) => setFocusState({ id, index: Math.max(0, tasks.findIndex((t) => t.id === id)) });

  useEffect(() => {
    if (focused) listRef.current?.querySelector(`[data-task-id="${focused.id}"]`)?.scrollIntoView({ block: 'nearest' });
  }, [focused]);

  const openTask = useCallback(
    (id: number | null) =>
      setParams(
        (p) => {
          const n = new URLSearchParams(p);
          if (id == null) n.delete('task');
          else n.set('task', String(id));
          return n;
        },
        { replace: true },
      ),
    [setParams],
  );

  const targets = (): Task[] => {
    if (selection.size > 0) return tasks.filter((t) => selection.has(t.id));
    return focused ? [focused] : [];
  };
  const fail = (e: unknown) => ui.notify(errorMessage(e));
  const move = (delta: number) => {
    const t = tasks[Math.max(0, Math.min(tasks.length - 1, index + delta))];
    if (t) setFocusId(t.id);
  };
  const reopen = (ts: Task[]) => {
    if (ts.length === 1) actions.update.mutate({ id: ts[0].id, closed: false }, { onError: fail });
    else actions.bulk.mutate({ ids: ts.map((t) => t.id), op: 'reopen' }, { onError: fail });
  };
  const toggleClosed = (ts = targets()) => {
    if (!ts.length) return;
    if (ts.every((t) => t.ended_at)) reopen(ts);
    else void flows.close(ts);
  };
  const addTags = (tags: string[]) => {
    const ts = targets();
    if (ts.length) actions.bulk.mutate({ ids: ts.map((t) => t.id), op: 'add_tags', tags }, { onError: fail });
  };
  const priorities = namespaceValues(nss, 'priority');
  const setPriority = (n: number) => {
    const ts = targets();
    if (!ts.length) return;
    if (n === 0) {
      actions.bulk.mutate({ ids: ts.map((t) => t.id), op: 'remove_tags', tags: priorities.map((p) => `priority:${p}`) }, { onError: fail });
    } else if (priorities[n - 1]) addTags([`priority:${priorities[n - 1]}`]);
  };
  const toggleStatus = (status: string) => {
    const ts = targets();
    if (!ts.length) return;
    if (ts.every((t) => statusOf(t.tags) === status)) reopen(ts);
    else addTags([`status:${status}`]);
  };
  const toggleTimer = () => {
    for (const t of targets()) (t.running_since ? actions.stop : actions.start).mutate(t.id, { onError: fail });
  };
  const deleteTargets = () => {
    const ts = targets();
    const ids = ts.map((t) => t.id);
    void flows.remove(ts, () => {
      setSelection(new Set());
      if (taskId && (ids.includes(taskId) || ts.some((t) => all.some((c) => c.id === taskId && c.parent_id === t.id)))) openTask(null);
    });
  };
  // Left folds the focused parent, or moves from a subtask to its parent; right unfolds.
  const fold = () => {
    if (!focused) return;
    const row = rows.find((r) => r.task.id === focused.id);
    if (row && row.children > 0 && !collapsed.has(focused.id)) setCollapsedOf(focused.id, true);
    else if (row?.depth === 1 && focused.parent_id != null) setFocusId(focused.parent_id);
  };
  const unfold = () => focused && setCollapsedOf(focused.id, false);
  const dropOn = (target: Task) => (ids: number[]) => {
    setDragging(false);
    const dragged = all.filter((t) => ids.includes(t.id) && t.id !== target.id);
    const err = reparentError(target, dragged);
    if (err) ui.notify(err);
    else void flows.reparent(dragged.filter((t) => t.parent_id !== target.id).map((t) => t.id), target);
  };
  const toggleSelect = () => {
    if (!focused) return;
    setSelection((s) => {
      const n = new Set(s);
      if (n.has(focused.id)) n.delete(focused.id);
      else n.add(focused.id);
      return n;
    });
    setAnchor(focused.id);
    move(1);
  };
  const rangeSelect = () => {
    if (!focused) return;
    const a = tasks.findIndex((t) => t.id === anchor);
    const [from, to] = a < 0 ? [index, index] : [Math.min(a, index), Math.max(a, index)];
    setSelection(new Set(tasks.slice(from, to + 1).map((t) => t.id)));
    if (a < 0) setAnchor(focused.id);
  };

  const g = 'Tasks';
  const bindings: Binding[] = [
    { keys: 'j', description: 'Next task', group: g, run: () => move(1) },
    { keys: 'down', description: 'Next task', group: g, hidden: true, run: () => move(1) },
    { keys: 'k', description: 'Previous task', group: g, run: () => move(-1) },
    { keys: 'up', description: 'Previous task', group: g, hidden: true, run: () => move(-1) },
    { keys: 'home', description: 'First task', group: g, run: () => tasks[0] && setFocusId(tasks[0].id) },
    { keys: 'G', description: 'Last task', group: g, run: () => tasks.length && setFocusId(tasks[tasks.length - 1].id) },
    { keys: 'end', description: 'Last task', group: g, hidden: true, run: () => tasks.length && setFocusId(tasks[tasks.length - 1].id) },
    { keys: 'left', description: 'Fold subtasks / go to parent', group: g, run: fold },
    { keys: 'right', description: 'Unfold subtasks', group: g, run: unfold },
    { keys: 'enter', description: 'Open task details', group: g, run: () => focused && openTask(focused.id) },
    { keys: 'o', description: 'Open task details', group: g, hidden: true, run: () => focused && openTask(focused.id) },
    { keys: 'e', description: 'Edit title', group: g, run: () => { if (focused) { openTask(focused.id); setFocusTitle((n) => n + 1); } } },
    { keys: 'escape', description: 'Close details / clear selection', group: g, run: () => (taskId ? openTask(null) : setSelection(new Set())) },
    { keys: 'x', description: 'Close / reopen', group: g, run: () => toggleClosed() },
    { keys: 'w', description: 'Toggle pending', group: g, run: () => toggleStatus('pending') },
    { keys: 'D', description: 'Toggle delegated', group: g, run: () => toggleStatus('delegated') },
    { keys: 'c', description: 'Cancel / reopen', group: g, run: () => toggleStatus('cancelled') },
    { keys: '1', description: 'Priority high', group: g, run: () => setPriority(1) },
    { keys: '2', description: 'Priority medium', group: g, run: () => setPriority(2) },
    { keys: '3', description: 'Priority low', group: g, run: () => setPriority(3) },
    { keys: '0', description: 'Clear priority', group: g, run: () => setPriority(0) },
    { keys: 's', description: 'Start / stop timer', group: g, run: toggleTimer },
    { keys: 'd', description: 'Set due date', group: g, run: () => targets().length && ui.pickDate(targets(), 'due') },
    { keys: 'r', description: 'Set reminder', group: g, run: () => targets().length && ui.pickDate(targets(), 'remind') },
    { keys: 'l', description: 'Log time spent', group: g, run: () => focused && ui.logTime(focused) },
    { keys: 't', description: 'Edit tags', group: g, run: () => targets().length && ui.pickTags(targets()) },
    { keys: 'p', description: 'Edit project', group: g, run: () => targets().length && ui.pickTags(targets(), 'project') },
    { keys: 'delete', description: 'Delete (undo available)', group: g, run: deleteTargets },
    { keys: '#', description: 'Delete (undo available)', group: g, hidden: true, run: deleteTargets },
    { keys: 'space', description: 'Toggle selection', group: 'Selection', run: toggleSelect },
    { keys: 'V', description: 'Select range from last selected', group: 'Selection', run: rangeSelect },
    { keys: '* a', description: 'Select all', group: 'Selection', run: () => setSelection(new Set(tasks.map((t) => t.id))) },
    { keys: '* n', description: 'Select none', group: 'Selection', run: () => setSelection(new Set()) },
  ];
  useHotkeys(bindings);

  const selectedCount = selection.size;

  return (
    <Box sx={{ display: 'flex', flex: 1, minHeight: 0 }}>
      <Box sx={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column' }}>
        <Box sx={{ px: 2, py: 1.5, display: 'flex', alignItems: 'baseline', gap: 1.5, borderBottom: 1, borderColor: 'divider' }}>
          <Typography variant="h6" sx={{ fontWeight: 700 }}>
            {title}
          </Typography>
          <Typography variant="body2" color="text.secondary">
            {all.length} task{all.length === 1 ? '' : 's'}
          </Typography>
          <Typography variant="caption" color="text.disabled" sx={{ fontFamily: 'monospace' }} noWrap>
            {q}
          </Typography>
          <Box sx={{ flex: 1 }} />
          {selectedCount > 0 && (
            <Chip color="primary" label={`${selectedCount} selected · x t p d 1-3 Del · Esc clears`} onDelete={() => setSelection(new Set())} />
          )}
        </Box>
        {error && (
          <Alert severity="error" sx={{ m: 2 }}>
            {errorMessage(error)}
          </Alert>
        )}
        <List ref={listRef} disablePadding sx={{ overflowY: 'auto', flex: 1 }}>
          {dragging && all.some((t) => t.parent_id != null) && (
            <Box
              {...topLevel.props}
              sx={{
                px: 2,
                py: 1,
                borderBottom: 1,
                borderColor: 'divider',
                color: 'text.secondary',
                bgcolor: topLevel.over ? 'action.selected' : 'action.hover',
                typography: 'caption',
              }}
            >
              Drop here to move to the top level
            </Box>
          )}
          {rows.map(({ task: t, depth, children, outsideParent }) => (
            <TaskRow
              key={t.id}
              task={t}
              depth={depth}
              childRows={children}
              collapsed={collapsed.has(t.id)}
              onToggleCollapse={() => setCollapsedOf(t.id, !collapsed.has(t.id))}
              outsideParent={outsideParent}
              onDropTasks={dropOn(t)}
              onDragEnd={() => setDragging(false)}
              now={t.running_since ? now : 0}
              focused={t.id === focused?.id}
              selected={selection.has(t.id)}
              open={t.id === taskId}
              onClick={(e) => {
                setFocusId(t.id);
                if (e.shiftKey || e.metaKey || e.ctrlKey) {
                  setSelection((s) => {
                    const n = new Set(s);
                    if (n.has(t.id)) n.delete(t.id);
                    else n.add(t.id);
                    return n;
                  });
                } else openTask(t.id);
              }}
              onToggle={() => toggleClosed([t])}
              onDragStart={(e) => {
                dragTasks(e, selection.has(t.id) ? [...selection] : [t.id]);
                // After the drag has started: changing the DOM in dragstart can cancel it.
                setTimeout(() => setDragging(true));
              }}
            />
          ))}
          {!isPending && !error && tasks.length === 0 && (
            <Box sx={{ p: 4, textAlign: 'center', color: 'text.secondary' }}>
              <Typography>Nothing here.</Typography>
              <Typography variant="body2">
                Press <b>q</b> to add a task, <b>/</b> to change the filter or <b>?</b> for all shortcuts.
              </Typography>
            </Box>
          )}
        </List>
      </Box>
      {taskId && (
        <Box sx={{ width: 420, flexShrink: 0, borderLeft: 1, borderColor: 'divider', bgcolor: 'background.paper' }}>
          <TaskDetail key={taskId} id={taskId} focusTitle={focusTitle} onClose={() => openTask(null)} onOpen={openTask} />
        </Box>
      )}
    </Box>
  );
}
