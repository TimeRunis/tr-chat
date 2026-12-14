-- name: CreateUser :one
INSERT INTO chat_user (account_key,display_name,password_hash,created_at)
VALUES (?, ?, ?, ?) ON CONFLICT(account_key) DO NOTHING RETURNING id;

-- name: Credentials :one
SELECT id,display_name,password_hash FROM chat_user WHERE account_key=? AND status='active';

-- name: UserByAccount :one
SELECT id,display_name FROM chat_user WHERE account_key=? AND status='active';

-- name: NewSession :one
INSERT INTO device_session (user_id,token_digest,device_name,expires_at,created_at)
VALUES (?,?,?,?,?) RETURNING id;

-- name: CurrentSession :one
SELECT s.id,s.user_id,u.display_name,s.expires_at
FROM device_session s JOIN chat_user u ON u.id=s.user_id
WHERE s.token_digest=? AND s.revoked_at IS NULL AND s.expires_at>? AND u.status='active';

-- name: Revoke :exec
UPDATE device_session SET revoked_at=? WHERE id=? AND revoked_at IS NULL;

-- name: SetDisplayName :exec
UPDATE chat_user SET display_name=? WHERE id=? AND status='active';

-- name: NotifyProfile :exec
INSERT INTO outbox_event(event_type,resource_id,recipient_id,available_at,created_at)
VALUES ('profile.changed',sqlc.arg(uid),sqlc.arg(uid),sqlc.arg(ts),sqlc.arg(ts));

-- name: NotifyRosterChange :exec
INSERT INTO outbox_event(event_type,resource_id,recipient_id,membership_id,available_at,created_at)
SELECT 'conversation.changed',m.conversation_id,m.user_id,m.membership_id,sqlc.arg(ts),sqlc.arg(ts)
FROM conversation_member self JOIN conversation_member m ON self.conversation_id=m.conversation_id
WHERE self.user_id=sqlc.arg(uid) AND self.active=1 AND m.active=1;
