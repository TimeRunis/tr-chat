-- name: CreateInvitation :exec
INSERT INTO conversation_invitation(conversation_id,inviter_id,invitee_id,created_at,client_request_id) VALUES (?,?,?,?,?)
ON CONFLICT(conversation_id,invitee_id) WHERE state='pending' DO NOTHING;

-- name: PendingInvitation :one
SELECT id FROM conversation_invitation WHERE conversation_id=? AND invitee_id=? AND state='pending';

-- name: InvitationInbox :many
SELECT i.id,i.conversation_id,c.kind,c.title,i.inviter_id,u.display_name,i.created_at,a.id AS avatar_id
FROM conversation_invitation i JOIN conversation c ON i.conversation_id=c.id
JOIN chat_user u ON u.id=i.inviter_id
LEFT JOIN avatar a ON a.user_id=u.id AND a.state='current' AND a.conversation_id IS NULL
WHERE i.invitee_id=? AND i.state='pending' AND c.dissolved_at IS NULL AND i.id>?
ORDER BY i.id LIMIT ?;

-- name: OwnInvitation :one
SELECT i.*, c.kind,c.latest_seq,c.dissolved_at FROM conversation_invitation i
JOIN conversation c ON c.id=i.conversation_id
WHERE i.id=? AND i.invitee_id=?;

-- name: DecideInvitation :exec
UPDATE conversation_invitation SET state=?,joined_membership=?,resolved_at=? WHERE id=? AND state='pending';

-- name: CancelInvitations :exec
UPDATE conversation_invitation SET state='cancelled',resolved_at=?
WHERE conversation_id=? AND state='pending' AND (sqlc.arg(actor)=0 OR inviter_id=sqlc.arg(actor));

-- name: DirectPending :one
SELECT id,invitee_id FROM conversation_invitation WHERE conversation_id=? AND state='pending';

-- name: PreviousInvitation :one
SELECT id,conversation_id,invitee_id,state FROM conversation_invitation WHERE inviter_id=? AND client_request_id=?;
