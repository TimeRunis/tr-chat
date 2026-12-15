-- Message sequence numbers stay stable. Each change replaces the previous
-- state, so offline clients need only the latest version of each message.
ALTER TABLE conversation ADD COLUMN latest_change_seq INTEGER NOT NULL DEFAULT 0 CHECK(latest_change_seq>=0);
ALTER TABLE message ADD COLUMN change_seq INTEGER NOT NULL DEFAULT 0 CHECK(change_seq>=0);
ALTER TABLE message ADD COLUMN edited_at INTEGER;
ALTER TABLE message ADD COLUMN recalled_at INTEGER;
ALTER TABLE message ADD COLUMN recalled_by INTEGER REFERENCES chat_user(id);

CREATE UNIQUE INDEX message_changes ON message(conversation_id,change_seq) WHERE change_seq>0;
CREATE INDEX recalled_messages ON message(conversation_id,seq,sender_id) WHERE recalled_at IS NOT NULL;

-- Exclude unread recalls from other people. Own messages are already
-- discounted by sent_count and sent_at_read.
CREATE VIEW member_progress AS
SELECT m.*, CAST((SELECT count(*) FROM message r
    WHERE r.conversation_id=m.conversation_id AND r.seq>m.read_seq
    AND r.sender_id<>m.user_id AND r.recalled_at IS NOT NULL) AS INTEGER) AS recalled_unread
FROM conversation_member m;
