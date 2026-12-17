// Subsets of the kala API types (web/src/api/types.ts) the extension uses.

export interface User {
  id: number;
  email: string;
  timezone: string;
}

export interface Task {
  id: number;
  title: string;
  tags: string[];
}

export interface Tag {
  id: number;
  name: string;
  color: string | null;
  open: number;
}

export interface Namespace {
  name: string;
  values: { value: string }[];
}

export interface TimeEntry {
  id: number;
  task_id: number;
  task_title: string;
  task_tags: string[];
  started_at: string;
}

export interface QuickParse {
  title: string;
  tags: string[];
  due_date?: string;
  remind_at?: string;
  /** Time already spent, logged as a completed time entry. */
  spent?: { started_at: string; stopped_at: string };
  parent_id?: number;
  parent_clear?: boolean;
  blocks?: number[];
  blocked_by?: number[];
  unblocks?: number[];
  unblocked_by?: number[];
  /** Titles of the tasks the ids above refer to. */
  refs?: Record<string, string>;
}

export interface ApiErrorBody {
  code: string;
  message: string;
}
