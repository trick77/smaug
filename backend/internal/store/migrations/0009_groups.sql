-- Similar patterns merged into one. A group is a pattern whose template is the rule for what belongs to it.

ALTER TABLE pattern ADD COLUMN grouped_at INTEGER; -- unix seconds; NULL = no group
-- The id of the group this pattern is a member of, NULL = none. Never that of a member, and never its own.
ALTER TABLE pattern ADD COLUMN merged_into TEXT;
-- 1 = the row was made by a grouping and goes with the group; 0 = lines made it.
ALTER TABLE pattern ADD COLUMN group_made INTEGER NOT NULL DEFAULT 0 CHECK (group_made IN (0, 1));

CREATE INDEX pattern_merged_into ON pattern (merged_into);
