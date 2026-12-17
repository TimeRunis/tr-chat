-- No reference to a chat attachment survives publication. A NULL lease
-- denotes a published object. Other rows are private writes or garbage.
CREATE TABLE sticker_file (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    sha256 TEXT NOT NULL,
    storage_config_id TEXT NOT NULL,
    provider TEXT NOT NULL,
    object_ref TEXT NOT NULL,
    media_type TEXT NOT NULL,
    byte_size INTEGER NOT NULL CHECK(byte_size > 0),
    is_animated BOOLEAN NOT NULL CHECK(is_animated IN (0,1)),
    lease_until INTEGER,
    unfavorited_at INTEGER
);
CREATE UNIQUE INDEX sticker_digest ON sticker_file(sha256) WHERE lease_until IS NULL;
CREATE INDEX sticker_cleanup ON sticker_file(lease_until) WHERE lease_until IS NOT NULL;
CREATE INDEX sticker_unfavorited ON sticker_file(unfavorited_at) WHERE unfavorited_at IS NOT NULL;

CREATE TABLE sticker_favorite (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES chat_user(id),
    sticker_file_id INTEGER NOT NULL REFERENCES sticker_file(id),
    created_at INTEGER NOT NULL,
    UNIQUE(user_id,sticker_file_id)
);
CREATE INDEX sticker_user_page ON sticker_favorite(user_id,id);
CREATE INDEX sticker_file_users ON sticker_favorite(sticker_file_id);

-- Keep the origin marker on expired messages even after object reclamation.
ALTER TABLE attachment ADD COLUMN sticker_file_id INTEGER CHECK(sticker_file_id > 0);
CREATE INDEX attachment_sticker ON attachment(sticker_file_id)
WHERE sticker_file_id IS NOT NULL AND state='bound';

-- Only stickers still visible in chat need a grace period.
CREATE TRIGGER retire_sticker AFTER DELETE ON sticker_favorite
WHEN NOT EXISTS(SELECT 1 FROM sticker_favorite WHERE sticker_file_id=OLD.sticker_file_id)
BEGIN
    UPDATE sticker_file SET unfavorited_at=CAST(unixepoch('subsec')*1000 AS INTEGER),
        lease_until=CASE WHEN NOT EXISTS(
            SELECT 1 FROM attachment WHERE sticker_file_id=OLD.sticker_file_id AND state='bound'
        ) THEN 0 END
    WHERE id=OLD.sticker_file_id;
END;

CREATE TRIGGER restore_sticker AFTER INSERT ON sticker_favorite
BEGIN
    UPDATE sticker_file SET unfavorited_at=NULL WHERE id=NEW.sticker_file_id;
END;
