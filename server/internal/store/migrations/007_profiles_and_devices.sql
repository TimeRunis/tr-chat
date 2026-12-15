-- Legacy sessions have no reliable client type. Keep the audit rows, but require a new login.
UPDATE device_session SET revoked_at=unixepoch()*1000 WHERE revoked_at IS NULL;
ALTER TABLE device_session ADD COLUMN device_type TEXT
    CHECK((device_type IS NOT NULL AND device_type IN ('mobile','desktop','tablet','web'))
       OR (device_type IS NULL AND revoked_at IS NOT NULL));
ALTER TABLE device_session ADD COLUMN client_version TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX one_device_per_type ON device_session(user_id,device_type) WHERE revoked_at IS NULL;

CREATE TABLE user_avatar (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES chat_user(id),
    storage_config_id TEXT NOT NULL,
    provider TEXT NOT NULL CHECK(provider IN ('local','sharepoint')),
    object_ref TEXT NOT NULL,
    byte_size INTEGER NOT NULL CHECK(byte_size>0),
    state TEXT NOT NULL CHECK(state IN ('uploading','current','deleting')),
    lease_until INTEGER,
    created_at INTEGER NOT NULL,
    CHECK((state='current')=(lease_until IS NULL))
);
CREATE UNIQUE INDEX one_avatar_per_user ON user_avatar(user_id) WHERE state='current';
CREATE INDEX avatars_by_user ON user_avatar(user_id,byte_size);
CREATE INDEX avatar_cleanup ON user_avatar(lease_until) WHERE lease_until IS NOT NULL;
