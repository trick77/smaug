-- 1 = the owner marked the host as not always on, e.g. a NAS that runs only at night: its silence is expected.

ALTER TABLE host ADD COLUMN intermittent INTEGER NOT NULL DEFAULT 0;
