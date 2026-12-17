import { Autocomplete, TextField } from '@mui/material';
import { useState } from 'react';
import { useOpenQuery, useTask, useTasks } from '../api/hooks';
import type { Task } from '../api/types';
import { relationQuery } from '../lib/quickadd';

interface Props {
  label: string;
  /** Only top-level tasks, for picking a parent. */
  topLevel?: boolean;
  exclude: number[];
  onPick: (task: Task) => void;
  onCancel: () => void;
}

/** Searches open tasks by title (or takes an id) and picks one. */
export function TaskPicker({ label, topLevel, exclude, onPick, onCancel }: Props) {
  const [input, setInput] = useState('');
  const { data: open = '' } = useOpenQuery();
  const id = /^#?\d+$/.test(input.trim()) ? Number(input.trim().replace('#', '')) : null;
  const q = id != null ? null : relationQuery({ key: topLevel ? 'parent' : 'blocks', partial: input }, open);
  const { data: found = [] } = useTasks(q ?? undefined, 20);
  const { data: one } = useTask(id);
  const options = (id != null ? (one && (!topLevel || one.parent_id == null) ? [one] : []) : found).filter((t) => !exclude.includes(t.id));
  return (
    <Autocomplete
      size="small"
      openOnFocus
      autoHighlight
      options={options}
      filterOptions={(o) => o}
      getOptionLabel={(t) => `#${t.id} ${t.title}`}
      inputValue={input}
      onInputChange={(_, v, reason) => reason !== 'reset' && setInput(v)}
      onChange={(_, t) => t && onPick(t)}
      onClose={(_, reason) => reason === 'escape' && onCancel()}
      noOptionsText={input ? 'No matching open task' : 'Type a title or an id'}
      renderInput={(params) => <TextField {...params} autoFocus label={label} onBlur={() => !input && onCancel()} />}
    />
  );
}
