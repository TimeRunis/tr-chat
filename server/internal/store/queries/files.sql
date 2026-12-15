-- name: FindUpload :one
SELECT * FROM attachment WHERE uploader_id=? AND client_upload_id=?;

-- name: StorageUsage :one
SELECT CAST(
    coalesce((SELECT sum(a.byte_size) FROM attachment a WHERE a.uploader_id=sqlc.arg(uid) AND a.state!='deleted'),0)
  + coalesce((SELECT sum(v.byte_size) FROM user_avatar v WHERE v.user_id=sqlc.arg(uid)),0)
  AS INTEGER);

-- name: StartUpload :one
INSERT INTO attachment(uploader_id,conversation_id,membership_id,client_upload_id,storage_config_id,provider,object_ref,
 original_name,media_type,byte_size,sha256,state,lease_token,lease_until,created_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,'uploading',?,?,?) RETURNING *;

-- name: FinishUpload :one
UPDATE attachment SET state='ready',object_ref=?,expires_at=?,lease_token=NULL,lease_until=NULL
WHERE id=? AND state='uploading' AND lease_token=? RETURNING *;

-- name: FailUpload :exec
UPDATE attachment SET state='deleting',lease_token=NULL,lease_until=0
WHERE id=? AND state='uploading' AND lease_token=?;

-- name: BindAttachment :execrows
UPDATE attachment SET state='bound',expires_at=NULL
WHERE id=? AND uploader_id=? AND conversation_id=? AND membership_id=? AND state='ready' AND expires_at>?;

-- name: FileDetails :many
SELECT id,original_name,media_type,byte_size FROM attachment WHERE state='bound' AND id IN (sqlc.slice('ids'));

-- name: DownloadFile :one
SELECT a.* FROM attachment a JOIN message msg ON msg.file_id=a.id AND msg.conversation_id=a.conversation_id
JOIN conversation_member m ON m.conversation_id=msg.conversation_id
WHERE a.id=? AND a.state='bound' AND m.user_id=? AND m.active=1 AND m.visible_from_seq<=msg.seq;

-- name: GroupFiles :many
WITH files AS (
    SELECT msg.id AS message_id,msg.seq,msg.sender_id,msg.created_at,u.display_name,
           a.id AS file_id,a.original_name,a.byte_size,a.media_type,
           CAST(CASE WHEN a.media_type LIKE 'image/%' THEN 'image'
                     WHEN a.media_type LIKE 'video/%' THEN 'video'
                     ELSE 'file' END AS TEXT) AS category
    FROM message msg
    JOIN attachment a ON a.id=msg.file_id AND a.conversation_id=msg.conversation_id
    JOIN chat_user u ON u.id=msg.sender_id
    WHERE msg.conversation_id=sqlc.arg(cid) AND msg.file_id IS NOT NULL AND a.state='bound'
      AND msg.seq>=sqlc.arg(start_seq) AND msg.seq<sqlc.arg(before_seq)
      AND EXISTS (SELECT 1 FROM conversation_member m WHERE m.conversation_id=sqlc.arg(cid)
                  AND m.membership_id=sqlc.arg(viewer_membership) AND m.active=1)
)
SELECT * FROM files WHERE CAST(sqlc.arg(filter) AS TEXT)='all' OR category=sqlc.arg(filter)
ORDER BY seq DESC LIMIT sqlc.arg(page_size);

-- name: ClaimExpiredFile :one
UPDATE attachment SET state='deleting',lease_until=sqlc.arg(until),lease_token=sqlc.arg(token)
WHERE id=(SELECT a.id FROM attachment a
WHERE (a.state='ready' AND a.expires_at<=sqlc.arg(now_ms)) OR (a.state IN ('uploading','deleting') AND a.lease_until<=sqlc.arg(now_ms))
ORDER BY a.id LIMIT 1) RETURNING *;

-- name: DeleteFileRecord :exec
UPDATE attachment SET state='deleted',lease_until=NULL,lease_token=NULL
WHERE id=? AND state='deleting' AND lease_token=?;
