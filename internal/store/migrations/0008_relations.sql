-- Subtasks: a task has at most one parent, one level deep (enforced by the
-- service). deleted_with records the parent whose trashing trashed this
-- task, so restoring the parent restores exactly those subtasks.
ALTER TABLE tasks ADD COLUMN parent_id INTEGER REFERENCES tasks (id) ON DELETE SET NULL;
ALTER TABLE tasks ADD COLUMN deleted_with INTEGER;
CREATE INDEX tasks_parent ON tasks (parent_id) WHERE parent_id IS NOT NULL;

-- parent:, blocks:, blockedby:, blocked: and subtasks: become reserved (quick
-- add and filters read them as relations); rename tags and namespaces that
-- used them, e.g. parent:home to parent-tag:home.
UPDATE tags SET name = 'parent-tag' || substr(name, 7) WHERE name LIKE 'parent:%';
UPDATE tags SET name = 'blocks-tag' || substr(name, 7) WHERE name LIKE 'blocks:%';
UPDATE tags SET name = 'blockedby-tag' || substr(name, 10) WHERE name LIKE 'blockedby:%';
UPDATE tags SET name = 'blocked-tag' || substr(name, 8) WHERE name LIKE 'blocked:%';
UPDATE tags SET name = 'subtasks-tag' || substr(name, 9) WHERE name LIKE 'subtasks:%';
UPDATE namespaces SET name = name || '-tag' WHERE name IN ('parent', 'blocks', 'blockedby', 'blocked', 'subtasks');

-- blocker_id blocks blocked_id.
CREATE TABLE task_blocks (
    blocker_id INTEGER NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    blocked_id INTEGER NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
    PRIMARY KEY (blocker_id, blocked_id),
    CHECK (blocker_id <> blocked_id)
);
CREATE INDEX task_blocks_blocked ON task_blocks (blocked_id);
