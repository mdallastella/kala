import {
  Box,
  Button,
  Checkbox,
  Chip,
  Divider,
  IconButton,
  List,
  ListItem,
  ListItemText,
  Stack,
  TextField,
  ToggleButton,
  ToggleButtonGroup,
  Tooltip,
  Typography,
} from '@mui/material';
import AddIcon from '@mui/icons-material/Add';
import AlarmIcon from '@mui/icons-material/Alarm';
import CloseIcon from '@mui/icons-material/Close';
import DeleteOutlinedIcon from '@mui/icons-material/DeleteOutlined';
import EventIcon from '@mui/icons-material/Event';
import FlagIcon from '@mui/icons-material/Flag';
import PlayArrowIcon from '@mui/icons-material/PlayArrow';
import StopIcon from '@mui/icons-material/Stop';
import { useEffect, useRef, useState } from 'react';
import Markdown from 'react-markdown';
import { errorMessage } from '../api/client';
import { useActions, useEntries, useNamespaces, useTask, useTasks } from '../api/hooks';
import type { Task, TaskRef } from '../api/types';
import { clock, dateOf, dateTimeLabel, dueLabel, duration, fullDateTime, isOverdue, timeLabel } from '../lib/format';
import { namespaceValues, priorityOf, PRIORITY_COLORS, statusOf } from '../lib/tags';
import { TagChip } from './TagChip';
import { QuickPreview, relationLabels, useQuickParse } from './QuickPreview';
import { useNow } from './TimerStrip';
import { TaskPicker } from './TaskPicker';
import { useTaskFlows } from './taskFlows';
import { useUi } from './ui';

const FAR_PAST = '2000-01-01T00:00:00Z';

interface Props {
  id: number;
  focusTitle: number;
  onClose: () => void;
  /** Opens another task in the panel. */
  onOpen: (id: number) => void;
}

/** Blurs the field on Escape so the next Escape closes the panel. */
const escBlur = (e: React.KeyboardEvent) => {
  if (e.key === 'Escape') {
    e.stopPropagation();
    (e.target as HTMLElement).blur();
  }
};

export function TaskDetail({ id, focusTitle, onClose, onOpen }: Props) {
  const { data: task, error } = useTask(id);
  const { data: nss } = useNamespaces();
  const { update, start, stop } = useActions();
  const flows = useTaskFlows();
  const ui = useUi();
  const now = useNow();
  // Edit buffers are only set while a field is being edited, so server
  // updates show through otherwise.
  const [titleDraft, setTitleDraft] = useState<string | null>(null);
  const [notesDraft, setNotesDraft] = useState<string | null>(null);
  const titleRef = useRef<HTMLInputElement>(null);
  const until = new Date(now + 86400000).toISOString().slice(0, 13) + ':00:00Z';
  const { data: entries = [] } = useEntries(FAR_PAST, until, id);
  // The title speaks the quick-add syntax, as when the task was added.
  const { preview: titleParse, error: titleError } = useQuickParse(titleDraft != null && titleDraft !== task?.title ? titleDraft : null, true);

  useEffect(() => {
    if (focusTitle > 0) titleRef.current?.focus();
  }, [focusTitle]);

  if (error) return <Box sx={{ p: 2 }}>Task not found.</Box>;
  if (!task) return null;

  const title = titleDraft ?? task.title;
  const save = (p: Parameters<typeof update.mutate>[0]) => update.mutate(p, { onError: (e) => ui.notify(errorMessage(e)) });
  const ended = task.ended_at != null;
  const prio = priorityOf(task.tags) ?? '';
  const status = statusOf(task.tags) ?? '';
  const statuses = namespaceValues(nss, 'status');
  const closing = nss?.find((n) => n.name === 'status')?.values.find((v) => v.terminal)?.value;
  const priorities = namespaceValues(nss, 'priority');
  const otherTags = task.tags.filter((t) => !t.startsWith('status:') && !t.startsWith('priority:'));
  const running = task.running_since ? (now - new Date(task.running_since).getTime()) / 1000 : 0;

  return (
    <Box sx={{ p: 2, display: 'flex', flexDirection: 'column', gap: 2, height: '100%', overflowY: 'auto' }}>
      <Box sx={{ display: 'flex', alignItems: 'flex-start', gap: 1 }}>
        <TextField
          inputRef={titleRef}
          variant="standard"
          fullWidth
          multiline
          value={title}
          onChange={(e) => setTitleDraft(e.target.value)}
          onBlur={() => {
            if (title.trim() && title !== task.title) save({ id, quick: title });
            setTitleDraft(null);
          }}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              (e.target as HTMLElement).blur();
            }
            escBlur(e);
          }}
          error={!!titleError}
          helperText={
            titleError ||
            (titleParse && (titleParse.tags.length > 0 || titleParse.due_date || titleParse.remind_at || titleParse.spent || relationLabels(titleParse).length > 0) ? (
              <QuickPreview preview={titleParse} showTitle={false} />
            ) : undefined)
          }
          slotProps={{
            input: { disableUnderline: true, sx: { fontSize: 18, fontWeight: 600 } },
            formHelperText: { component: 'div' },
          }}
        />
        <Typography variant="caption" color="text.disabled" sx={{ mt: 1, fontVariantNumeric: 'tabular-nums' }}>
          #{task.id}
        </Typography>
        <Tooltip title="Close panel (Esc)">
          <IconButton size="small" onClick={onClose}>
            <CloseIcon fontSize="small" />
          </IconButton>
        </Tooltip>
      </Box>

      <Stack direction="row" spacing={1} useFlexGap sx={{ flexWrap: 'wrap' }}>
        <ToggleButtonGroup
          size="small"
          exclusive
          value={status}
          onChange={(_, v: string | null) => {
            // An open parent asks about its subtasks; an ended one (cancelled) just changes status.
            if (v && v === closing && !task.ended_at && task.subtasks.open > 0) void flows.close([task]);
            else if (v) save({ id, add_tags: [`status:${v}`] });
          }}
        >
          {statuses.map((s) => (
            <ToggleButton key={s} value={s} sx={{ px: 1.25, py: 0.25, textTransform: 'none' }}>
              {s}
            </ToggleButton>
          ))}
        </ToggleButtonGroup>
        <ToggleButtonGroup
          size="small"
          exclusive
          value={prio}
          onChange={(_, v: string | null) =>
            save(v ? { id, add_tags: [`priority:${v}`] } : { id, remove_tags: prio ? [`priority:${prio}`] : [] })
          }
        >
          {priorities.map((p) => (
            <ToggleButton key={p} value={p} sx={{ px: 1, py: 0.25 }} aria-label={p}>
              <Tooltip title={task.priority_derived && task.priority === p ? `${p} · from due date` : p}>
                <FlagIcon sx={{ fontSize: 16, color: PRIORITY_COLORS[p], opacity: !prio && task.priority_derived && task.priority !== p ? 0.35 : 1 }} />
              </Tooltip>
            </ToggleButton>
          ))}
        </ToggleButtonGroup>
      </Stack>

      <Box>
        <Typography variant="overline" color="text.secondary">
          Tags
        </Typography>
        <Box sx={{ display: 'flex', gap: 0.5, flexWrap: 'wrap', alignItems: 'center' }}>
          {otherTags.map((t) => (
            <TagChip key={t} name={t} onDelete={() => save({ id, remove_tags: [t] })} />
          ))}
          <Button size="small" onClick={() => ui.pickTags([task])}>
            Edit (t)
          </Button>
          <Button size="small" onClick={() => ui.pickTags([task], 'project')}>
            Project (p)
          </Button>
        </Box>
      </Box>

      <Stack direction="row" spacing={1}>
        <Chip
          icon={<EventIcon />}
          label={task.due_date ? dueLabel(task.due_date) : 'No due date'}
          color={!ended && isOverdue(task.due_date) ? 'error' : 'default'}
          variant="outlined"
          onClick={() => ui.pickDate([task], 'due')}
          onDelete={task.due_date ? () => save({ id, due_date: null }) : undefined}
        />
        <Chip
          icon={<AlarmIcon />}
          label={task.remind_at ? dateTimeLabel(task.remind_at) : 'No reminder'}
          variant="outlined"
          onClick={() => ui.pickDate([task], 'remind')}
          onDelete={task.remind_at ? () => save({ id, remind_at: null }) : undefined}
        />
      </Stack>

      <Box>
        <Typography variant="overline" color="text.secondary">
          Notes
        </Typography>
        {notesDraft != null ? (
          <TextField
            autoFocus
            fullWidth
            multiline
            minRows={4}
            value={notesDraft}
            onChange={(e) => setNotesDraft(e.target.value)}
            onBlur={() => {
              if (notesDraft !== task.notes) save({ id, notes: notesDraft });
              setNotesDraft(null);
            }}
            onKeyDown={escBlur}
            placeholder="Markdown supported"
            slotProps={{ input: { sx: { fontFamily: 'ui-monospace, monospace', fontSize: 13 } } }}
          />
        ) : (
          <Box
            tabIndex={0}
            onClick={() => setNotesDraft(task.notes)}
            onKeyDown={(e) => e.key === 'Enter' && setNotesDraft(task.notes)}
            sx={{
              minHeight: 48,
              p: 1,
              borderRadius: 1,
              border: 1,
              borderColor: 'divider',
              cursor: 'text',
              '& p': { my: 0.5 },
              '& pre': { overflowX: 'auto' },
              fontSize: 13,
            }}
          >
            {task.notes ? (
              <Markdown>{task.notes}</Markdown>
            ) : (
              <Typography variant="body2" color="text.disabled">
                Click to add notes…
              </Typography>
            )}
          </Box>
        )}
      </Box>

      <Relations task={task} onOpen={onOpen} save={save} />

      <Box>
        <Box sx={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
          <Typography variant="overline" color="text.secondary">
            Time · {duration(task.tracked_seconds + running)}
            {task.subtasks_tracked_seconds > 0 && ` · ${duration(task.tracked_seconds + running + task.subtasks_tracked_seconds)} incl. subtasks`}
          </Typography>
          {task.running_since ? (
            <Button size="small" startIcon={<StopIcon />} onClick={() => stop.mutate(id)}>
              Stop {clock(running)} (s)
            </Button>
          ) : (
            <Button size="small" startIcon={<PlayArrowIcon />} onClick={() => start.mutate(id)}>
              Start (s)
            </Button>
          )}
        </Box>
        <List dense disablePadding>
          {entries.slice(0, 20).map((e) => (
            <ListItem key={e.id} disableGutters sx={{ py: 0 }}>
              <ListItemText
                primary={`${dueLabel(dateOf(e.started_at))} ${timeLabel(e.started_at)}–${e.stopped_at ? timeLabel(e.stopped_at) : 'now'}`}
                secondary={e.note || undefined}
              />
              <Typography variant="caption" sx={{ fontVariantNumeric: 'tabular-nums' }}>
                {duration(e.stopped_at ? e.seconds : (now - new Date(e.started_at).getTime()) / 1000)}
              </Typography>
            </ListItem>
          ))}
        </List>
      </Box>

      <Box sx={{ flex: 1 }} />
      <Divider />
      <Box sx={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
        <Typography variant="caption" color="text.secondary">
          Created {fullDateTime(task.created_at)}
          {task.ended_at && ` · ended ${fullDateTime(task.ended_at)}`}
        </Typography>
        <Button
          size="small"
          color="error"
          startIcon={<DeleteOutlinedIcon />}
          onClick={() => void flows.remove([task], onClose)}
        >
          Delete
        </Button>
      </Box>
    </Box>
  );
}

type Save = (p: Parameters<ReturnType<typeof useActions>['update']['mutate']>[0]) => void;

/** Parent, subtasks and blocking links of a task. */
function Relations({ task, onOpen, save }: { task: Task; onOpen: (id: number) => void; save: Save }) {
  const id = task.id;
  const [picking, setPicking] = useState<'parent' | 'blocks' | 'blocked_by' | null>(null);
  const [subtask, setSubtask] = useState('');
  const { create } = useActions();
  const ui = useUi();
  const flows = useTaskFlows();
  const isParent = task.subtasks.total > 0;
  const { data: subtasks = [] } = useTasks(isParent ? `parent:${id} sort:created` : undefined);
  const linked = [id, ...task.blocks.map((b) => b.id), ...task.blocked_by.map((b) => b.id)];
  const ref = (r: TaskRef, onDelete: () => void, label: string) => (
    <Chip
      key={r.id}
      size="small"
      label={`#${r.id} ${r.title}`}
      onClick={() => onOpen(r.id)}
      onDelete={onDelete}
      sx={{ textDecoration: r.ended ? 'line-through' : undefined, maxWidth: '100%' }}
      aria-label={`${label} ${r.title}`}
    />
  );
  const addSubtask = () => {
    if (!subtask.trim()) return;
    create.mutate(
      { quick: `${subtask} parent:${id}` },
      { onSuccess: () => setSubtask(''), onError: (e) => ui.notify(errorMessage(e)) },
    );
  };
  return (
    <Box>
      <Typography variant="overline" color="text.secondary">
        Relations
      </Typography>
      <Stack spacing={1}>
        {task.parent_id != null && (
          <Box sx={{ display: 'flex', gap: 1, alignItems: 'center' }}>
            <Typography variant="body2" color="text.secondary" sx={{ width: 76, flexShrink: 0 }}>
              Subtask of
            </Typography>
            {task.parent ? (
              ref(task.parent, () => save({ id, parent_id: null }), 'Parent')
            ) : (
              <Chip size="small" label="a task in the trash" onDelete={() => save({ id, parent_id: null })} />
            )}
          </Box>
        )}
        {task.parent_id == null && (
          <Box>
            <Box sx={{ display: 'flex', gap: 1, alignItems: 'center' }}>
              <Typography variant="body2" color="text.secondary" sx={{ flex: 1 }}>
                {isParent ? `Subtasks · ${task.subtasks.total - task.subtasks.open}/${task.subtasks.total} done` : 'Subtasks'}
              </Typography>
            </Box>
            <List dense disablePadding>
              {subtasks.map((c) => (
                <ListItem key={c.id} disableGutters sx={{ py: 0, gap: 1 }}>
                  <Checkbox
                    size="small"
                    checked={c.ended_at != null}
                    sx={{ p: 0.25 }}
                    onChange={(_, v) => (v ? void flows.close([c]) : save({ id: c.id, closed: false }))}
                    slotProps={{ input: { 'aria-label': c.ended_at ? `Reopen ${c.title}` : `Close ${c.title}` } }}
                  />
                  <Typography
                    variant="body2"
                    noWrap
                    onClick={() => onOpen(c.id)}
                    sx={{ flex: 1, cursor: 'pointer', textDecoration: c.ended_at ? 'line-through' : undefined, color: c.ended_at ? 'text.disabled' : undefined }}
                  >
                    {c.title}
                  </Typography>
                </ListItem>
              ))}
            </List>
            <TextField
              variant="standard"
              fullWidth
              size="small"
              placeholder="Add a subtask (quick-add syntax)…"
              value={subtask}
              onChange={(e) => setSubtask(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault();
                  addSubtask();
                }
                escBlur(e);
              }}
              slotProps={{ input: { startAdornment: <AddIcon fontSize="small" sx={{ mr: 0.5, color: 'text.disabled' }} /> } }}
            />
          </Box>
        )}
        {(task.blocked_by.length > 0 || task.blocks.length > 0) && (
          <Box sx={{ display: 'grid', gridTemplateColumns: '76px 1fr', gap: 1, alignItems: 'center' }}>
            {task.blocked_by.length > 0 && (
              <>
                <Typography variant="body2" color={task.blocked ? 'warning.main' : 'text.secondary'}>
                  Blocked by
                </Typography>
                <Box sx={{ display: 'flex', gap: 0.5, flexWrap: 'wrap', minWidth: 0 }}>
                  {task.blocked_by.map((b) => ref(b, () => save({ id, remove_blocked_by: [b.id] }), 'Blocked by'))}
                </Box>
              </>
            )}
            {task.blocks.length > 0 && (
              <>
                <Typography variant="body2" color="text.secondary">
                  Blocks
                </Typography>
                <Box sx={{ display: 'flex', gap: 0.5, flexWrap: 'wrap', minWidth: 0 }}>
                  {task.blocks.map((b) => ref(b, () => save({ id, remove_blocks: [b.id] }), 'Blocks'))}
                </Box>
              </>
            )}
          </Box>
        )}
        {picking ? (
          <TaskPicker
            label={picking === 'parent' ? 'Parent task' : picking === 'blocks' ? 'This task blocks…' : 'This task is blocked by…'}
            topLevel={picking === 'parent'}
            exclude={picking === 'parent' ? [id] : linked}
            onCancel={() => setPicking(null)}
            onPick={(t) => {
              setPicking(null);
              if (picking === 'parent') save({ id, parent_id: t.id });
              else if (picking === 'blocks') save({ id, add_blocks: [t.id] });
              else save({ id, add_blocked_by: [t.id] });
            }}
          />
        ) : (
          <Box sx={{ display: 'flex', gap: 0.5, flexWrap: 'wrap' }}>
            {task.parent_id == null && !isParent && (
              <Button size="small" onClick={() => setPicking('parent')}>
                Set parent
              </Button>
            )}
            <Button size="small" onClick={() => setPicking('blocked_by')}>
              Blocked by…
            </Button>
            <Button size="small" onClick={() => setPicking('blocks')}>
              Blocks…
            </Button>
          </Box>
        )}
      </Stack>
    </Box>
  );
}
