-- Extend the role CHECK while preserving existing direct memberships and cursors.
ALTER TABLE conversation ADD COLUMN dissolved_at INTEGER;
ALTER TABLE conversation ADD COLUMN creation_digest TEXT;

ALTER TABLE conversation_member RENAME TO conversation_member_v1;
CREATE TABLE conversation_member (
    conversation_id INTEGER NOT NULL REFERENCES conversation(id),
    user_id INTEGER NOT NULL REFERENCES chat_user(id),
    role TEXT NOT NULL CHECK(role IN ('owner','admin','member')),
    active INTEGER NOT NULL DEFAULT 1 CHECK(active IN (0,1)),
    membership_id TEXT NOT NULL UNIQUE,
    visible_from_seq INTEGER NOT NULL CHECK(visible_from_seq > 0),
    read_seq INTEGER NOT NULL CHECK(read_seq >= visible_from_seq - 1),
    sent_count INTEGER NOT NULL DEFAULT 0 CHECK(sent_count >= 0),
    sent_at_read INTEGER NOT NULL DEFAULT 0 CHECK(sent_at_read BETWEEN 0 AND sent_count),
    created_at INTEGER NOT NULL,
    PRIMARY KEY(conversation_id, user_id)
);
INSERT INTO conversation_member
    (conversation_id,user_id,role,active,membership_id,visible_from_seq,read_seq,sent_count,sent_at_read,created_at)
SELECT conversation_id,user_id,role,active,membership_id,visible_from_seq,read_seq,sent_count,sent_at_read,created_at
FROM conversation_member_v1;
DROP TABLE conversation_member_v1;
CREATE INDEX member_by_user ON conversation_member(user_id,active,conversation_id);
CREATE UNIQUE INDEX one_group_owner ON conversation_member(conversation_id)
WHERE role='owner' AND active=1;
