-- Apply after workbench_authorization_up.sql on an existing workbench schema.
-- Keep every existing and future institution capped by default.
ALTER TABLE workbench_organizations
  ADD COLUMN unlimited_seats BOOLEAN NOT NULL DEFAULT FALSE;
