-- name: StartAvatar :one
INSERT INTO user_avatar(user_id,storage_config_id,provider,object_ref,byte_size,state,lease_until,created_at)
VALUES (?,?,?,?,?,'uploading',?,?) RETURNING id;

-- name: RetireAvatar :execrows
UPDATE user_avatar SET state='deleting',lease_until=0 WHERE user_id=? AND state='current';

-- name: PublishAvatar :execrows
UPDATE user_avatar SET state='current',object_ref=?,lease_until=NULL
WHERE id=? AND user_id=? AND state='uploading';

-- name: CurrentAvatar :one
SELECT a.* FROM user_avatar a JOIN chat_user u ON u.id=a.user_id
WHERE a.user_id=? AND a.state='current' AND u.status='active';

-- name: ClaimExpiredAvatar :one
UPDATE user_avatar SET state='deleting',lease_until=sqlc.arg(until)
WHERE id=(SELECT a.id FROM user_avatar a WHERE a.lease_until<=sqlc.arg(now_ms)
          ORDER BY a.lease_until LIMIT 1) RETURNING *;

-- name: DeleteAvatarRecord :exec
DELETE FROM user_avatar WHERE id=? AND state='deleting';
