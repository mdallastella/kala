import { Button, Dialog, DialogActions, DialogContent, DialogTitle, TextField } from '@mui/material';
import { useEffect, useState } from 'react';
import { errorMessage } from '../api/client';
import { parseQuick, useActions } from '../api/hooks';
import type { QuickParse, Task } from '../api/types';
import { spentExpr } from '../lib/quickadd';
import { spentLabel } from './QuickPreview';

interface Props {
  task: Task;
  onClose: () => void;
  onError: (msg: string) => void;
}

const HINT = '45m, 2h, 1h30m 9:00';
const EXTRA_WORDS = 'only a duration and an optional start time, e.g. 1h30m 9:00';

/** Parses `<duration> [HH:MM]` as quick-add's spent: would, rejecting any other words. */
async function resolve(expr: string): Promise<NonNullable<QuickParse['spent']>> {
  const p = await parseQuick(`x spent:${expr}`);
  if (p.title !== 'x' || !p.spent) throw new Error(EXTRA_WORDS);
  return p.spent;
}

/**
 * Logs time already spent on a task with quick-add's spent: syntax (45m, 1h30m 9:00): a completed
 * time entry ending now, or starting at HH:MM today.
 */
export function SpentPrompt({ task, onClose, onError }: Props) {
  const [input, setInput] = useState('');
  // The parse of the expression `for`; typing ahead of the server leaves them apart.
  const [parsed, setParsed] = useState<{ for: string; spent?: NonNullable<QuickParse['spent']>; error?: string }>({ for: '' });
  const { update } = useActions();
  const expr = spentExpr(input);

  useEffect(() => {
    if (!expr) return;
    let stale = false;
    const t = setTimeout(() => {
      resolve(expr)
        .then((spent) => !stale && setParsed({ for: expr, spent }))
        .catch((e) => !stale && setParsed({ for: expr, error: errorMessage(e) }));
    }, 120);
    return () => {
      stale = true;
      clearTimeout(t);
    };
  }, [expr]);

  const current = expr && parsed.for === expr ? parsed : null;
  const error = current?.error ?? '';

  const save = async () => {
    if (!expr || update.isPending) return;
    // Enter can come before the typed expression was parsed: check it now.
    if (!current) {
      try {
        await resolve(expr);
      } catch (e) {
        setParsed({ for: expr, error: errorMessage(e) });
        return;
      }
    } else if (current.error) {
      return;
    }
    try {
      await update.mutateAsync({ id: task.id, quick: `spent:${expr}` });
      onClose();
    } catch (e) {
      onError(errorMessage(e));
    }
  };

  return (
    <Dialog open onClose={onClose} fullWidth maxWidth="xs">
      <DialogTitle sx={{ pb: 1 }} noWrap>
        Log time · {task.title}
      </DialogTitle>
      <DialogContent>
        <TextField
          autoFocus
          fullWidth
          sx={{ mt: 0.5 }}
          label={HINT}
          value={input}
          onChange={(e) => setInput(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              void save();
            }
          }}
          error={!!error}
          helperText={error || (current?.spent ? spentLabel(current.spent) : 'Ends now, or starts at HH:MM today')}
          slotProps={{ formHelperText: { role: error ? 'alert' : undefined } }}
        />
      </DialogContent>
      <DialogActions>
        <Button onClick={onClose}>Cancel</Button>
        <Button variant="contained" disabled={!expr || !!error || update.isPending} onClick={() => void save()}>
          Log
        </Button>
      </DialogActions>
    </Dialog>
  );
}
