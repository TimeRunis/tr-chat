-- name: StartAvatar :one
INSERT INTO avatar(user_id,conversation_id,storage_config_id,provider,object_ref,byte_size,state,lease_until,created_at,
media_type,client_upload_id,membership_id,device_id)
VALUES (?,?,?,?,?,?,'uploading',?,?,?,?,?,?) RETURNING *;

-- name: FindAvatarUpload :one
SELECT * FROM avatar WHERE user_id=? AND client_upload_id=?;

-- name: SaveAvatarProgress :execrows
UPDATE avatar SET object_ref=sqlc.arg(progress),lease_until=sqlc.arg(until)
WHERE id=sqlc.arg(id) AND state='uploading' AND object_ref=sqlc.arg(reserved) AND lease_until>sqlc.arg(now_ms);

-- name: FailAvatar :exec
UPDATE avatar SET state='deleting',lease_until=0 WHERE id=? AND state='uploading';

-- name: RetireAvatar :execrows
UPDATE avatar SET state='deleting',lease_until=0
WHERE user_id=? AND conversation_id IS NULL AND state='current';

-- name: RetireGroupAvatar :execrows
UPDATE avatar SET state='deleting',lease_until=0 WHERE conversation_id=? AND state='current';

-- name: PublishAvatar :execrows
UPDATE avatar SET state='current',object_ref=?,lease_until=NULL
WHERE id=? AND user_id=? AND conversation_id IS ? AND state='uploading';

-- name: CurrentAvatar :one
SELECT a.* FROM avatar a JOIN chat_user u ON u.id=a.user_id
WHERE a.user_id=? AND a.conversation_id IS NULL AND a.state='current' AND u.status='active';

-- name: CurrentGroupAvatar :one
SELECT a.* FROM avatar a JOIN conversation c ON c.id=a.conversation_id
JOIN conversation_member m ON m.conversation_id=c.id
WHERE c.id=? AND c.kind='group' AND c.dissolved_at IS NULL AND m.user_id=? AND m.active=1 AND a.state='current';

-- name: ExpiredAvatar :one
SELECT * FROM avatar WHERE lease_until<=sqlc.arg(now_ms) ORDER BY lease_until LIMIT 1;

-- name: ClaimExpiredAvatar :execrows
UPDATE avatar SET state='deleting',lease_until=sqlc.arg(until)
WHERE id=sqlc.arg(id) AND object_ref=sqlc.arg(original) AND lease_until<=sqlc.arg(now_ms);

-- name: ExtendAvatarLease :exec
UPDATE avatar SET lease_until=sqlc.arg(until),object_ref=sqlc.arg(progress)
WHERE id=sqlc.arg(id) AND state='uploading' AND object_ref=sqlc.arg(original) AND lease_until<=sqlc.arg(now_ms);

-- name: DeleteAvatarRecord :exec
DELETE FROM avatar WHERE id=? AND state='deleting';
