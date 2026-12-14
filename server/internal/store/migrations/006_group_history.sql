-- NULL grants all history, zero hides pre-join messages, N grants the last N.
ALTER TABLE conversation ADD COLUMN history_limit INTEGER
    CHECK(history_limit IS NULL OR (kind='group' AND history_limit BETWEEN 0 AND 2147483647));

-- Old memberships always started at the first message after joining.
ALTER TABLE conversation_member ADD COLUMN joined_seq INTEGER NOT NULL DEFAULT 0 CHECK(joined_seq>=0);
UPDATE conversation_member SET joined_seq=visible_from_seq-1;

CREATE INDEX message_files_by_conversation ON message(conversation_id,seq DESC)
WHERE file_id IS NOT NULL;
