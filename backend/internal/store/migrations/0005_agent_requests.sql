-- What the agents asked of the hub in the interval, hellos and cursors too; 0 in intervals before this was counted.

ALTER TABLE stat_sample ADD COLUMN requests INTEGER NOT NULL DEFAULT 0;
