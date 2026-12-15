ALTER TABLE attachment ADD COLUMN is_animated BOOLEAN NOT NULL DEFAULT 0 CHECK(is_animated IN (0,1));

-- Previously published avatars were always encoded as PNG.
ALTER TABLE avatar ADD COLUMN media_type TEXT NOT NULL DEFAULT 'image/png';
ALTER TABLE avatar ADD COLUMN client_upload_id TEXT;
ALTER TABLE avatar ADD COLUMN membership_id TEXT;
ALTER TABLE avatar ADD COLUMN device_id INTEGER;
CREATE UNIQUE INDEX avatar_upload ON avatar(user_id,client_upload_id) WHERE client_upload_id IS NOT NULL;
