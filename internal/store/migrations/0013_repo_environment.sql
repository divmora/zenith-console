-- What a repository's sandboxes need: image, setup script, variables
-- (store.RepoEnvironment). Secret variables are named, never stored.
ALTER TABLE repos ADD COLUMN environment JSONB NOT NULL DEFAULT '{}';
