-- Subtasks: a task has at most one parent, one level deep (enforced by the
-- service). deleted_with records the parent whose trashing trashed this
-- task, so restoring the parent restores exactly those subtasks.
ALTER TABLE tasks ADD COLUMN parent_id INTEGER REFERENCES tasks (id) ON DELETE SET NULL;
ALTER TABLE tasks ADD COLUMN deleted_with INTEGER;
CREATE INDEX tasks_parent ON tasks (parent_id) WHERE parent_id IS NOT NULL;

-- blocker_id blocks blocked_id.
CREATE TABLE task_blocks (
    blocker_id INTEGER NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    blocked_id INTEGER NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    PRIMARY KEY (blocker_id, blocked_id),
    CHECK (blocker_id <> blocked_id)
);
CREATE INDEX task_blocks_blocked ON task_blocks (blocked_id);
