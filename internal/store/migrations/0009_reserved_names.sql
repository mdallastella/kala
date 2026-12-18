-- Pick one free replacement per user and reserved namespace. Check namespace
-- definitions and tag roots (the first segment, or a bare tag such as
-- parent-tag) so unrelated tag trees stay separate. Import picks names the
-- same way (quickadd.Unreserver).
CREATE TEMP TABLE used_names (user_id INTEGER, name TEXT, PRIMARY KEY(user_id, name));
INSERT INTO used_names
SELECT user_id, name FROM namespaces
UNION
SELECT user_id, CASE WHEN instr(name, ':') > 0 THEN substr(name, 1, instr(name, ':') - 1) ELSE name END FROM tags;

CREATE TEMP TABLE replacements AS
WITH RECURSIVE candidates(user_id, original, replacement) AS (
    SELECT user_id, name, name || '-tag' FROM used_names
    WHERE name IN ('parent', 'blocks', 'blockedby', 'blocked', 'subtasks')
    UNION ALL
    SELECT c.user_id, original, replacement || '-tag' FROM candidates c
    JOIN used_names u ON u.user_id = c.user_id AND u.name = replacement
)
SELECT * FROM candidates c WHERE NOT EXISTS (
    SELECT 1 FROM used_names u WHERE u.user_id = c.user_id AND u.name = replacement
);

UPDATE tags SET name = r.replacement || substr(tags.name, instr(tags.name, ':'))
FROM replacements r WHERE tags.user_id = r.user_id
AND substr(tags.name, 1, instr(tags.name, ':') - 1) = r.original;
UPDATE namespaces SET name = r.replacement FROM replacements r
WHERE namespaces.user_id = r.user_id AND namespaces.name = r.original;
DROP TABLE replacements;
DROP TABLE used_names;

-- Discard inconsistent cascade markers from earlier imports.
UPDATE tasks SET deleted_with = NULL WHERE deleted_with IS NOT NULL AND
    (deleted_at IS NULL OR parent_id IS NOT deleted_with OR NOT EXISTS (
        SELECT 1 FROM tasks p WHERE p.id = tasks.parent_id AND p.deleted_at IS NOT NULL
    ));
