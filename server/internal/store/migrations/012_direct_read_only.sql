-- Retain the peer's conversation entry without granting write access.
ALTER TABLE conversation_member ADD COLUMN read_only BOOLEAN NOT NULL DEFAULT 0
    CHECK(read_only IN (0,1) AND (read_only=0 OR active=1));

DROP VIEW member_progress;
CREATE VIEW member_progress AS
SELECT m.*, CAST((SELECT count(*) FROM message r
    WHERE r.conversation_id=m.conversation_id AND r.seq>m.read_seq
    AND r.sender_id<>m.user_id AND r.recalled_at IS NOT NULL) AS INTEGER) AS recalled_unread
FROM conversation_member m;

CREATE INDEX attachment_by_conversation ON attachment(conversation_id);
CREATE INDEX event_by_resource ON outbox_event(event_type, resource_id);
