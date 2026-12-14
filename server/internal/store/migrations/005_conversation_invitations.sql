CREATE TABLE conversation_invitation (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    conversation_id INTEGER NOT NULL REFERENCES conversation(id),
    inviter_id INTEGER NOT NULL REFERENCES chat_user(id),
    invitee_id INTEGER NOT NULL REFERENCES chat_user(id),
    state TEXT NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','accepted','declined','cancelled')),
    client_request_id TEXT,
    joined_membership TEXT,
    created_at INTEGER NOT NULL,
    resolved_at INTEGER,
    UNIQUE(inviter_id,client_request_id),
    CHECK(inviter_id != invitee_id),
    CHECK((state='accepted') = (joined_membership IS NOT NULL))
);
CREATE UNIQUE INDEX pending_conversation_invitation ON conversation_invitation(conversation_id,invitee_id) WHERE state='pending';
CREATE INDEX invitation_inbox ON conversation_invitation(invitee_id,state,id);
CREATE INDEX attachment_by_user_state ON attachment(uploader_id,state);

-- Notify each device, including when a manager loses the right to invite.
CREATE TRIGGER notify_conversation_invite AFTER INSERT ON conversation_invitation
BEGIN
    INSERT INTO outbox_event(event_type,resource_id,recipient_id,available_at,created_at)
    VALUES ('invitation.changed',NEW.id,NEW.invitee_id,NEW.created_at,NEW.created_at);
END;
CREATE TRIGGER notify_conversation_decision AFTER UPDATE OF state ON conversation_invitation
WHEN OLD.state != NEW.state
BEGIN
    INSERT INTO outbox_event(event_type,resource_id,recipient_id,available_at,created_at)
    VALUES ('invitation.changed',NEW.id,NEW.invitee_id,NEW.resolved_at,NEW.resolved_at);
    INSERT INTO outbox_event(event_type,resource_id,recipient_id,available_at,created_at)
    VALUES ('invitation.changed',NEW.id,NEW.inviter_id,NEW.resolved_at,NEW.resolved_at);
END;

-- A direct conversation from the test build has no recorded consent.
UPDATE conversation_member SET active=0
WHERE conversation_id IN (SELECT id FROM conversation WHERE kind='direct');
