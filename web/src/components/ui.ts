import { createContext, useContext } from 'react';
import type { Task } from '../api/types';

export interface NotifyAction {
  label: string;
  run: () => void;
}

export interface ConfirmOptions {
  title: string;
  message?: string;
  /** Label of the destructive button; defaults to "Delete". */
  confirmLabel?: string;
}

export interface Choice {
  value: string;
  label: string;
  destructive?: boolean;
}

export interface ChooseOptions {
  title: string;
  message?: string;
  /** Answers besides Cancel; the last one is emphasised. */
  choices: Choice[];
}

export interface Ui {
  notify: (message: string, action?: NotifyAction) => void;
  quickAdd: (opts?: { timer?: boolean; prefill?: string }) => void;
  palette: (prefill?: string) => void;
  help: () => void;
  pickTags: (tasks: Task[], mode?: 'tags' | 'project') => void;
  pickDate: (tasks: Task[], kind: 'due' | 'remind') => void;
  /** Logs time already spent on a task. */
  logTime: (task: Task) => void;
  /** Asks before a destructive action; resolves true when confirmed. */
  confirm: (opts: ConfirmOptions) => Promise<boolean>;
  /** Asks to pick one of several answers; resolves null on Cancel. */
  choose: (opts: ChooseOptions) => Promise<string | null>;
  /** The filter currently shown, used as quick-add context. */
  currentQuery: string;
}

export const UiContext = createContext<Ui | null>(null);

export function useUi(): Ui {
  const v = useContext(UiContext);
  if (!v) throw new Error('useUi outside UiProvider');
  return v;
}
