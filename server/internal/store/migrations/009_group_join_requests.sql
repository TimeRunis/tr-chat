ALTER TABLE conversation ADD COLUMN join_policy TEXT NOT NULL DEFAULT 'approval'
    CHECK(join_policy IN ('approval','open') AND (kind='group' OR join_policy='approval'));

CREATE TABLE group_join_request (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    conversation_id INTEGER NOT NULL REFERENCES conversation(id),
    applicant_id INTEGER NOT NULL REFERENCES chat_user(id),
    client_request_id TEXT NOT NULL,
    message TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK(state IN ('pending','approved','rejected','cancelled')),
    reviewer_id INTEGER REFERENCES chat_user(id),
    remark TEXT NOT NULL DEFAULT '',
    joined_membership TEXT,
    created_at INTEGER NOT NULL,
    resolved_at INTEGER,
    UNIQUE(applicant_id,client_request_id),
    CHECK((state='pending') = (resolved_at IS NULL)),
    CHECK((state='approved') = (joined_membership IS NOT NULL)),
    CHECK(reviewer_id IS NULL OR (reviewer_id!=applicant_id AND state IN ('approved','rejected'))),
    CHECK(state!='rejected' OR reviewer_id IS NOT NULL),
    CHECK(remark='' OR reviewer_id IS NOT NULL)
);
CREATE UNIQUE INDEX pending_group_join ON group_join_request(conversation_id,applicant_id) WHERE state='pending';
CREATE INDEX group_join_inbox ON group_join_request(conversation_id,id) WHERE state='pending';
CREATE INDEX group_join_by_applicant ON group_join_request(applicant_id,id);

-- Only send refresh hints. Access to the management inbox is rechecked at delivery.
CREATE TRIGGER notify_join_request AFTER INSERT ON group_join_request
WHEN NEW.state='pending'
BEGIN
    INSERT INTO outbox_event(event_type,resource_id,recipient_id,membership_id,available_at,created_at)
    SELECT 'join_request.changed',NEW.id,user_id,membership_id,NEW.created_at,NEW.created_at
    FROM conversation_member WHERE conversation_id=NEW.conversation_id AND active=1 AND role IN ('owner','admin');
END;
CREATE TRIGGER notify_join_decision AFTER UPDATE OF state ON group_join_request
WHEN OLD.state!=NEW.state
BEGIN
    INSERT INTO outbox_event(event_type,resource_id,recipient_id,available_at,created_at)
    VALUES ('join_request.changed',NEW.id,NEW.applicant_id,NEW.resolved_at,NEW.resolved_at);
    INSERT INTO outbox_event(event_type,resource_id,recipient_id,membership_id,available_at,created_at)
    SELECT 'join_request.changed',NEW.id,user_id,membership_id,NEW.resolved_at,NEW.resolved_at
    FROM conversation_member WHERE conversation_id=NEW.conversation_id AND active=1 AND role IN ('owner','admin');
END;
