CREATE TABLE chat_user (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    account_key TEXT NOT NULL UNIQUE,
    display_name TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active','disabled')),
    created_at INTEGER NOT NULL
);

CREATE TABLE device_session (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES chat_user(id),
    token_digest TEXT NOT NULL UNIQUE,
    device_name TEXT NOT NULL,
    expires_at INTEGER NOT NULL,
    revoked_at INTEGER,
    created_at INTEGER NOT NULL
);
CREATE INDEX device_user_expiry ON device_session(user_id, expires_at);

CREATE TABLE conversation (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    kind TEXT NOT NULL CHECK(kind IN ('direct','group')),
    direct_key TEXT UNIQUE,
    title TEXT,
    creator_id INTEGER NOT NULL REFERENCES chat_user(id),
    client_request_id TEXT NOT NULL,
    latest_seq INTEGER NOT NULL DEFAULT 0 CHECK(latest_seq >= 0),
    last_activity_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE(creator_id, client_request_id),
    CHECK((kind='direct') = (direct_key IS NOT NULL))
);

CREATE TABLE conversation_member (
    conversation_id INTEGER NOT NULL REFERENCES conversation(id),
    user_id INTEGER NOT NULL REFERENCES chat_user(id),
    role TEXT NOT NULL CHECK(role IN ('owner','member')),
    active INTEGER NOT NULL DEFAULT 1 CHECK(active IN (0,1)),
    membership_id TEXT NOT NULL UNIQUE,
    visible_from_seq INTEGER NOT NULL CHECK(visible_from_seq > 0),
    read_seq INTEGER NOT NULL CHECK(read_seq >= visible_from_seq - 1),
    sent_count INTEGER NOT NULL DEFAULT 0 CHECK(sent_count >= 0),
    sent_at_read INTEGER NOT NULL DEFAULT 0 CHECK(sent_at_read BETWEEN 0 AND sent_count),
    created_at INTEGER NOT NULL,
    PRIMARY KEY(conversation_id, user_id)
);
CREATE INDEX member_by_user ON conversation_member(user_id, active, conversation_id);

CREATE TABLE attachment (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    uploader_id INTEGER NOT NULL REFERENCES chat_user(id),
    conversation_id INTEGER NOT NULL REFERENCES conversation(id),
    membership_id TEXT NOT NULL,
    client_upload_id TEXT NOT NULL,
    storage_config_id TEXT NOT NULL,
    provider TEXT NOT NULL CHECK(provider IN ('local','sharepoint')),
    object_ref TEXT NOT NULL,
    original_name TEXT NOT NULL,
    media_type TEXT NOT NULL,
    byte_size INTEGER CHECK(byte_size >= 0),
    sha256 TEXT,
    state TEXT NOT NULL CHECK(state IN ('uploading','ready','bound','deleting','deleted')),
    lease_token TEXT,
    lease_until INTEGER,
    expires_at INTEGER,
    created_at INTEGER NOT NULL,
    UNIQUE(uploader_id, client_upload_id)
);
CREATE INDEX attachment_expiry ON attachment(state, expires_at);
CREATE INDEX attachment_lease ON attachment(state, lease_until);

CREATE TABLE message (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    conversation_id INTEGER NOT NULL REFERENCES conversation(id),
    seq INTEGER NOT NULL CHECK(seq > 0),
    sender_id INTEGER NOT NULL REFERENCES chat_user(id),
    membership_id TEXT NOT NULL,
    sender_ordinal INTEGER NOT NULL CHECK(sender_ordinal > 0),
    client_message_id TEXT NOT NULL,
    request_digest TEXT NOT NULL,
    kind TEXT NOT NULL,
    body TEXT,
    file_id INTEGER UNIQUE REFERENCES attachment(id),
    created_at INTEGER NOT NULL,
    UNIQUE(conversation_id, seq),
    UNIQUE(sender_id, client_message_id),
    CHECK((kind='text' AND body IS NOT NULL AND file_id IS NULL)
       OR (kind='file' AND file_id IS NOT NULL AND body IS NULL))
);
CREATE INDEX message_by_sender ON message(conversation_id, sender_id, membership_id, seq);

CREATE TABLE outbox_event (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    event_type TEXT NOT NULL,
    resource_id INTEGER NOT NULL,
    recipient_id INTEGER REFERENCES chat_user(id),
    membership_id TEXT,
    state TEXT NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','processing','done','failed')),
    available_at INTEGER NOT NULL,
    lease_token TEXT,
    lease_until INTEGER,
    attempts INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);
CREATE INDEX event_pending ON outbox_event(state, available_at, id);
CREATE INDEX event_lease ON outbox_event(state, lease_until);
