ALTER TABLE tracker_records ADD COLUMN excluded INTEGER NOT NULL DEFAULT 0 CHECK(excluded IN (0,1));
ALTER TABLE tracker_records ADD COLUMN binding_revision INTEGER NOT NULL DEFAULT 0;
UPDATE tracker_records SET excluded=1 WHERE state='unlinked';
INSERT INTO schema_migrations VALUES(7);
