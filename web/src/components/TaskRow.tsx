import { Box, Checkbox, IconButton, ListItemButton, Tooltip, Typography } from '@mui/material';
import AlarmIcon from '@mui/icons-material/Alarm';
import BlockIcon from '@mui/icons-material/Block';
import ChevronRightIcon from '@mui/icons-material/ChevronRight';
import ExpandMoreIcon from '@mui/icons-material/ExpandMore';
import LockOutlinedIcon from '@mui/icons-material/LockOutlined';
import FlagIcon from '@mui/icons-material/Flag';
import ForwardIcon from '@mui/icons-material/Forward';
import HourglassEmptyIcon from '@mui/icons-material/HourglassEmpty';
import NotesIcon from '@mui/icons-material/Notes';
import PlayArrowIcon from '@mui/icons-material/PlayArrow';
import { memo } from 'react';
import type { Task, TaskRef } from '../api/types';
import { useTaskDrop } from '../lib/dnd';
import { clock, dateTimeLabel, dueLabel, duration, isOverdue } from '../lib/format';
import { chipTags, PRIORITY_COLORS, statusOf } from '../lib/tags';
import { TagChip } from './TagChip';

/** Exposes a status icon to screen readers (SvgIcon hides icons by default). */
const named = (label: string) => ({ role: 'img', 'aria-hidden': false, 'aria-label': label });

interface Props {
  task: Task;
  focused: boolean;
  selected: boolean;
  open: boolean;
  now: number;
  onClick: (e: React.MouseEvent) => void;
  onToggle: () => void;
  onDragStart?: (e: React.DragEvent) => void;
  onDragEnd?: () => void;
  /** 1 indents a subtask under its parent. */
  depth?: number;
  /** Subtasks listed under this row; shows a collapse toggle. */
  childRows?: number;
  collapsed?: boolean;
  onToggleCollapse?: () => void;
  /** The parent of a subtask listed without it. */
  outsideParent?: TaskRef;
  /** Tasks dropped on the row become its subtasks. */
  onDropTasks?: (ids: number[]) => void;
}

/** Subtask progress: done of total. */
export function subtaskLabel(t: Task): string {
  return `${t.subtasks.total - t.subtasks.open}/${t.subtasks.total}`;
}

export const TaskRow = memo(function TaskRow({
  task,
  focused,
  selected,
  open,
  now,
  onClick,
  onToggle,
  onDragStart,
  onDragEnd,
  depth = 0,
  childRows = 0,
  collapsed = false,
  onToggleCollapse,
  outsideParent,
  onDropTasks,
}: Props) {
  const drop = useTaskDrop((ids) => onDropTasks?.(ids), onDropTasks != null);
  const ended = task.ended_at != null;
  const prio = task.priority;
  const status = statusOf(task.tags);
  const running = task.running_since ? (now - new Date(task.running_since).getTime()) / 1000 : 0;
  return (
    <ListItemButton
      data-task-id={task.id}
      data-hotkeys
      className={focused ? 'kala-focused' : undefined}
      selected={selected || open}
      onClick={onClick}
      draggable={onDragStart != null}
      onDragStart={onDragStart}
      onDragEnd={onDragEnd}
      {...drop.props}
      sx={{
        py: 0.5,
        pl: 1 + depth * 3.5,
        gap: 1,
        borderBottom: 1,
        borderColor: 'divider',
        alignItems: 'center',
        minHeight: 40,
        outline: drop.over ? 2 : 0,
        outlineColor: 'primary.main',
        outlineOffset: -2,
        '& .kala-id': { visibility: 'hidden' },
        '&:hover .kala-id, &.kala-focused .kala-id': { visibility: 'visible' },
      }}
    >
      <Box sx={{ width: 20, display: 'flex', ml: -0.5 }}>
        {childRows > 0 && (
          <IconButton
            size="small"
            tabIndex={-1}
            aria-label={collapsed ? `Show ${childRows} subtasks` : 'Hide subtasks'}
            aria-expanded={!collapsed}
            onClick={(e) => {
              e.stopPropagation();
              onToggleCollapse?.();
            }}
            sx={{ p: 0 }}
          >
            {collapsed ? <ChevronRightIcon sx={{ fontSize: 18 }} /> : <ExpandMoreIcon sx={{ fontSize: 18 }} />}
          </IconButton>
        )}
      </Box>
      <Checkbox
        size="small"
        checked={ended}
        tabIndex={-1}
        onClick={(e) => {
          e.stopPropagation();
          onToggle();
        }}
        sx={{ p: 0.5 }}
        slotProps={{ input: { 'aria-label': ended ? 'Reopen' : 'Close' } }}
      />
      <Box sx={{ width: 16, display: 'flex' }}>
        {prio && (
          <Tooltip title={task.priority_derived ? `${prio} · from due date` : prio}>
            <FlagIcon {...named(`Priority ${prio}${task.priority_derived ? ' from due date' : ''}`)} sx={{ fontSize: 16, color: PRIORITY_COLORS[prio] ?? 'text.secondary', opacity: task.priority_derived ? 0.35 : 1 }} />
          </Tooltip>
        )}
      </Box>
      <Box sx={{ flex: 1, minWidth: 0, display: 'flex', alignItems: 'center', gap: 1 }}>
        <Typography
          variant="body2"
          noWrap
          sx={{ textDecoration: ended ? 'line-through' : undefined, color: ended ? 'text.disabled' : 'text.primary', flexShrink: 1, minWidth: 40 }}
        >
          {task.title}
        </Typography>
        <Typography className="kala-id" variant="caption" color="text.disabled" sx={{ fontVariantNumeric: 'tabular-nums' }}>
          #{task.id}
        </Typography>
        {outsideParent && (
          <Typography variant="caption" color="text.secondary" noWrap sx={{ flexShrink: 3, minWidth: 30 }}>
            ↳ {outsideParent.title}
          </Typography>
        )}
        {task.subtasks.total > 0 && (
          <Tooltip title={`${task.subtasks.open} of ${task.subtasks.total} subtasks open`}>
            <Typography
              variant="caption"
              aria-label={`${task.subtasks.open} of ${task.subtasks.total} subtasks open`}
              sx={{ px: 0.75, borderRadius: 1, bgcolor: 'action.hover', color: task.subtasks.open ? 'text.secondary' : 'success.main', fontVariantNumeric: 'tabular-nums' }}
            >
              {subtaskLabel(task)}
            </Typography>
          </Tooltip>
        )}
        {task.blocked && (
          <Tooltip title={`Blocked by ${task.blocked_by.filter((b) => !b.ended).map((b) => `“${b.title}”`).join(', ')}`}>
            <LockOutlinedIcon {...named('Blocked')} sx={{ fontSize: 14, color: 'warning.main' }} />
          </Tooltip>
        )}
        {task.notes && <NotesIcon {...named('Has notes')} sx={{ fontSize: 14, color: 'text.disabled' }} />}
        {status === 'pending' && (
          <Tooltip title="Pending">
            <HourglassEmptyIcon {...named('Pending')} sx={{ fontSize: 14, color: 'warning.main' }} />
          </Tooltip>
        )}
        {status === 'delegated' && (
          <Tooltip title="Delegated">
            <ForwardIcon {...named('Delegated')} sx={{ fontSize: 14, color: 'info.main' }} />
          </Tooltip>
        )}
        {status === 'cancelled' && (
          <Tooltip title="Cancelled">
            <BlockIcon {...named('Cancelled')} sx={{ fontSize: 14, color: 'text.disabled' }} />
          </Tooltip>
        )}
        <Box sx={{ display: 'flex', gap: 0.5, overflow: 'hidden', flexShrink: 2 }}>
          {chipTags(task.tags).map((t) => (
            <TagChip key={t} name={t} short />
          ))}
        </Box>
      </Box>
      {task.remind_at && !task.reminded_at && (
        <Tooltip title={`Reminder ${dateTimeLabel(task.remind_at)}`}>
          <AlarmIcon {...named(`Reminder ${dateTimeLabel(task.remind_at)}`)} sx={{ fontSize: 16, color: 'text.secondary' }} />
        </Tooltip>
      )}
      {task.running_since ? (
        <Typography variant="caption" sx={{ color: 'primary.main', fontWeight: 600, fontVariantNumeric: 'tabular-nums', display: 'flex', alignItems: 'center' }}>
          <PlayArrowIcon sx={{ fontSize: 14 }} />
          {clock(running)}
        </Typography>
      ) : (
        (task.tracked_seconds > 0 || task.subtasks_tracked_seconds > 0) && (
          <Tooltip title={task.subtasks_tracked_seconds > 0 ? `${duration(task.tracked_seconds)} on this task · ${duration(task.subtasks_tracked_seconds)} on subtasks` : ''}>
            <Typography variant="caption" color="text.secondary" sx={{ fontVariantNumeric: 'tabular-nums' }}>
              {task.tracked_seconds > 0 && duration(task.tracked_seconds)}
              {task.subtasks_tracked_seconds > 0 && ` +${duration(task.subtasks_tracked_seconds)}`}
            </Typography>
          </Tooltip>
        )
      )}
      {task.due_date && (
        <Typography
          variant="caption"
          sx={{ width: 84, textAlign: 'right', color: !ended && isOverdue(task.due_date) ? 'error.main' : 'text.secondary', fontWeight: !ended && isOverdue(task.due_date) ? 600 : 400 }}
        >
          {dueLabel(task.due_date)}
        </Typography>
      )}
    </ListItemButton>
  );
});
