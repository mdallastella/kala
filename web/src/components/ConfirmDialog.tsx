import { Button, Dialog, DialogActions, DialogContent, DialogContentText, DialogTitle } from '@mui/material';
import { useId } from 'react';
import type { Choice } from './ui';

interface Props {
  title: string;
  message?: string;
  /** Answers besides Cancel, the last one emphasised. */
  choices: Choice[];
  onAnswer: (value: string | null) => void;
}

/** Asks before an action; focus starts on Cancel, which answers null. */
export function ConfirmDialog({ title, message, choices, onAnswer }: Props) {
  const id = useId();
  return (
    <Dialog open onClose={() => onAnswer(null)} maxWidth="xs" fullWidth aria-labelledby={`${id}-title`} aria-describedby={message ? `${id}-message` : undefined}>
      <DialogTitle id={`${id}-title`}>{title}</DialogTitle>
      {message && (
        <DialogContent>
          <DialogContentText id={`${id}-message`} sx={{ whiteSpace: 'pre-line' }}>
            {message}
          </DialogContentText>
        </DialogContent>
      )}
      <DialogActions>
        <Button autoFocus onClick={() => onAnswer(null)}>
          Cancel
        </Button>
        {choices.map((c, i) => (
          <Button
            key={c.value}
            variant={i === choices.length - 1 ? 'contained' : 'text'}
            color={c.destructive ? 'error' : 'primary'}
            onClick={() => onAnswer(c.value)}
          >
            {c.label}
          </Button>
        ))}
      </DialogActions>
    </Dialog>
  );
}
