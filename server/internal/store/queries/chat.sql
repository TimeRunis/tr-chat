-- name: CreateDirect :exec
INSERT INTO conversation(kind, direct_key, creator_id, client_request_id, created_at, last_activity_at)
VALUES ('direct',?,?,?,?,?);

-- name: CreatedConversation :one
SELECT id, direct_key, creation_digest, dissolved_at FROM conversation WHERE creator_id=? AND client_request_id=?;

-- name: DirectID :one
SELECT id FROM conversation WHERE direct_key=?;

-- name: DisplayName :one
SELECT display_name FROM chat_user WHERE id=? AND status='active';

-- name: Member :one
SELECT membership_id,visible_from_seq,read_only FROM conversation_member WHERE conversation_id=? AND user_id=? AND active=1;

-- name: ConversationRows :many
SELECT c.id,c.kind,c.latest_seq,c.latest_change_seq,c.last_activity_at,c.history_limit,c.join_policy,m.membership_id,m.visible_from_seq,m.role,m.read_only,
       m.read_seq,m.sent_count,m.sent_at_read,m.recalled_unread,coalesce(c.title,u.display_name,'') AS display_name,
       u.id AS peer_id,a.id AS avatar_id,g.id AS group_avatar_id,
       msg.id AS last_id, msg.sender_id, msg.client_message_id, msg.body, msg.created_at, msg.file_id,
       msg.kind AS last_kind, msg.change_seq, msg.edited_at, msg.recalled_at, msg.recalled_by
FROM member_progress m JOIN conversation c ON m.conversation_id=c.id
LEFT JOIN conversation_member peer ON c.kind='direct' AND peer.conversation_id=c.id AND peer.user_id!=m.user_id
LEFT JOIN chat_user u ON u.id=peer.user_id
LEFT JOIN avatar a ON a.user_id=u.id AND a.state='current' AND a.conversation_id IS NULL
LEFT JOIN avatar g ON g.conversation_id=c.id AND g.state='current'
LEFT JOIN message msg ON msg.conversation_id=c.id AND msg.seq=c.latest_seq AND msg.seq>=m.visible_from_seq
WHERE m.user_id=sqlc.arg(user_id) AND m.active=1 AND c.dissolved_at IS NULL
AND (CAST(sqlc.arg(targets) AS TEXT)='[]' OR c.id IN (SELECT value FROM json_each(sqlc.arg(targets))))
AND (c.last_activity_at,c.id)<(sqlc.arg(cursor_time),sqlc.arg(cursor_id))
ORDER BY c.last_activity_at DESC,c.id DESC LIMIT sqlc.arg(page_size);

-- name: Progress :many
SELECT c.id,c.latest_seq,c.latest_change_seq,m.membership_id,m.visible_from_seq,m.read_seq,m.sent_count,m.sent_at_read,m.recalled_unread,c.kind,c.title,c.history_limit,c.join_policy,m.role,m.read_only,g.id AS group_avatar_id
FROM member_progress m JOIN conversation c ON m.conversation_id=c.id
LEFT JOIN avatar g ON g.conversation_id=c.id AND g.state='current'
WHERE m.user_id=? AND m.active=1 AND m.conversation_id>? AND c.dissolved_at IS NULL
ORDER BY m.conversation_id LIMIT ?;

-- name: PriorMessage :one
SELECT * FROM message WHERE sender_id=? AND client_message_id=?;

-- name: AdvanceConversation :one
UPDATE conversation SET latest_seq=latest_seq+1,last_activity_at=? WHERE id=? RETURNING latest_seq;

-- name: AdvanceSender :one
UPDATE conversation_member SET sent_count=sent_count+1 WHERE conversation_id=? AND user_id=? RETURNING sent_count;

-- name: InsertMessage :one
INSERT INTO message(conversation_id,seq,sender_id,membership_id,sender_ordinal,client_message_id,request_digest,kind,body,file_id,created_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?) RETURNING *;

-- name: Older :many
SELECT msg.* FROM message msg WHERE msg.conversation_id=sqlc.arg(conversation_id) AND msg.seq>=sqlc.arg(start_seq) AND msg.seq<sqlc.arg(before_seq)
AND EXISTS (SELECT 1 FROM conversation_member v WHERE v.conversation_id=sqlc.arg(conversation_id)
    AND v.membership_id=sqlc.arg(viewer_membership) AND v.active=1)
ORDER BY seq DESC LIMIT sqlc.arg(page_size);

-- name: Newer :many
SELECT msg.* FROM message msg WHERE msg.conversation_id=sqlc.arg(conversation_id) AND msg.seq>=sqlc.arg(start_seq) AND msg.seq>sqlc.arg(after_seq)
AND EXISTS (SELECT 1 FROM conversation_member v WHERE v.conversation_id=sqlc.arg(conversation_id)
    AND v.membership_id=sqlc.arg(viewer_membership) AND v.active=1)
ORDER BY seq LIMIT sqlc.arg(page_size);

-- name: EnqueueMessage :exec
INSERT INTO outbox_event(event_type,resource_id,available_at,created_at)
VALUES (?,?,?,?);

-- name: ReadState :one
SELECT c.latest_seq,m.membership_id,m.read_seq,m.sent_count,m.sent_at_read,m.recalled_unread,m.read_only
FROM member_progress m JOIN conversation c ON m.conversation_id=c.id
WHERE m.conversation_id=? AND m.user_id=? AND m.active=1;

-- name: SentAt :one
SELECT sender_ordinal FROM message
WHERE conversation_id=? AND sender_id=? AND membership_id=? AND seq<=?
ORDER BY seq DESC LIMIT 1;

-- name: AdvanceRead :exec
UPDATE conversation_member SET read_seq=?,sent_at_read=?
WHERE conversation_id=? AND user_id=? AND membership_id=? AND active=1;

-- name: EnqueueRead :exec
INSERT INTO outbox_event(event_type,resource_id,recipient_id,membership_id,available_at,created_at)
VALUES ('read.updated',?,?,?,?,?);

-- name: Pending :many
SELECT id, resource_id, event_type, recipient_id, membership_id, created_at,
    CAST(coalesce((SELECT i.state FROM conversation_invitation i WHERE i.id=outbox_event.resource_id AND event_type='invitation.changed'),'') AS TEXT) AS invitation_state
FROM outbox_event WHERE state='pending' AND event_type IN ('message.created','message.edited','message.recalled','message.file_invalidated','read.updated','conversation.changed','profile.changed','invitation.changed','join_request.changed')
AND available_at<=? ORDER BY available_at,id LIMIT 32;

-- name: ByID :one
SELECT * FROM message WHERE id=?;

-- name: Recipients :many
SELECT m.user_id,m.membership_id, s.id AS device_id
FROM conversation_member m JOIN device_session s ON s.user_id=m.user_id
JOIN chat_user u ON u.id=m.user_id
WHERE m.conversation_id=sqlc.arg(conversation_id) AND m.active=1
AND (m.joined_seq<sqlc.arg(message_seq) OR CAST(sqlc.arg(is_change) AS INTEGER)=1)
AND m.visible_from_seq<=sqlc.arg(message_seq)
AND u.status='active' AND s.revoked_at IS NULL AND s.expires_at>sqlc.arg(expires_at);

-- name: Delivered :exec
UPDATE outbox_event SET state='done' WHERE id IN (sqlc.slice('ids'));

-- name: Devices :many
SELECT s.id FROM device_session s JOIN chat_user u ON u.id=s.user_id
WHERE s.user_id=? AND s.revoked_at IS NULL AND s.expires_at>? AND u.status='active';
