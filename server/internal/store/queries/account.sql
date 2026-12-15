-- name: CreateUser :one
INSERT INTO chat_user (account_key,display_name,password_hash,created_at)
VALUES (?, ?, ?, ?) ON CONFLICT(account_key) DO NOTHING RETURNING id;

-- name: Credentials :one
SELECT u.id,u.display_name,u.password_hash,a.id AS avatar_id
FROM chat_user u LEFT JOIN avatar a ON a.user_id=u.id AND a.state='current' AND a.conversation_id IS NULL
WHERE u.account_key=? AND u.status='active';

-- name: UserByAccount :one
SELECT u.id,u.display_name,a.id AS avatar_id
FROM chat_user u LEFT JOIN avatar a ON a.user_id=u.id AND a.state='current' AND a.conversation_id IS NULL
WHERE u.account_key=? AND u.status='active';

-- name: Profile :one
SELECT u.id,u.display_name,a.id AS avatar_id
FROM chat_user u LEFT JOIN avatar a ON a.user_id=u.id AND a.state='current' AND a.conversation_id IS NULL
WHERE u.id=? AND u.status='active';

-- name: SharedConversation :one
SELECT 1 FROM conversation_member self JOIN conversation_member peer ON peer.conversation_id=self.conversation_id
WHERE self.user_id=sqlc.arg(viewer_id) AND self.active=1 AND peer.user_id=sqlc.arg(peer_id) AND peer.active=1 LIMIT 1;

-- name: PresencePeers :many
SELECT DISTINCT peer.user_id FROM conversation_member self JOIN conversation_member peer ON peer.conversation_id=self.conversation_id
WHERE self.user_id=? AND self.active=1 AND peer.active=1 AND peer.user_id!=self.user_id;

-- name: ReplaceDevice :one
UPDATE device_session SET revoked_at=? WHERE user_id=? AND device_type=? AND revoked_at IS NULL RETURNING id;

-- name: NewSession :one
INSERT INTO device_session (user_id,token_digest,device_name,device_type,client_version,expires_at,created_at)
VALUES (?,?,?,?,?,?,?) RETURNING id;

-- name: CurrentSession :one
SELECT s.id,s.user_id,u.display_name,s.expires_at,s.device_type,s.client_version,a.id AS avatar_id
FROM device_session s JOIN chat_user u ON u.id=s.user_id
LEFT JOIN avatar a ON a.user_id=u.id AND a.state='current' AND a.conversation_id IS NULL
WHERE s.token_digest=? AND s.revoked_at IS NULL AND s.expires_at>? AND u.status='active';

-- name: Revoke :exec
UPDATE device_session SET revoked_at=? WHERE id=? AND revoked_at IS NULL;

-- name: ActiveDevice :one
SELECT id FROM device_session WHERE id=? AND user_id=? AND revoked_at IS NULL AND expires_at>?;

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
