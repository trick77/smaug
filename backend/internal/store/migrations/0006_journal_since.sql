-- The hub's clock when the host's agent began to read its systemd journal; NULL = it never did.

ALTER TABLE host ADD COLUMN journal_since INTEGER;
