-- name: FindUpload :one
SELECT * FROM attachment WHERE uploader_id=? AND client_upload_id=?;

-- name: StorageUsage :one
SELECT CAST(
    coalesce((SELECT sum(objects.size) FROM (
        SELECT max(a.byte_size) AS size FROM attachment a
        WHERE a.uploader_id=sqlc.arg(uid) AND a.state!='deleted' AND a.sticker_file_id IS NULL
        GROUP BY coalesce(a.shared_object_id,a.id)
    ) objects),0)
  + coalesce((SELECT sum(v.byte_size) FROM avatar v WHERE v.user_id=sqlc.arg(uid)),0)
  AS INTEGER);

-- name: StartUpload :one
INSERT INTO attachment(uploader_id,conversation_id,membership_id,client_upload_id,storage_config_id,provider,object_ref,
 original_name,media_type,byte_size,sha256,client_sha256,is_animated,state,lease_token,lease_until,created_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,'uploading',?,?,?) RETURNING *;

-- name: SaveFileProgress :execrows
UPDATE attachment SET object_ref=sqlc.arg(progress),lease_until=sqlc.arg(until)
WHERE id=sqlc.arg(id) AND state='uploading' AND object_ref=sqlc.arg(reserved) AND lease_until>sqlc.arg(now_ms);

-- name: FinishUpload :one
UPDATE attachment SET state='ready',object_ref=?,expires_at=?,media_type=?,is_animated=?,sha256=?,lease_token=NULL,lease_until=NULL
WHERE id=? AND state='uploading' AND lease_token=? RETURNING *;

-- name: FailUpload :exec
UPDATE attachment SET state='deleting',lease_token=NULL,lease_until=0
WHERE id=? AND state='uploading' AND lease_token=?;

-- name: BindAttachment :execrows
UPDATE attachment SET state='bound',expires_at=NULL
WHERE id=? AND uploader_id=? AND conversation_id=? AND membership_id=? AND state='ready' AND expires_at>?;

-- name: ForwardAttachment :one
INSERT INTO attachment(uploader_id,conversation_id,membership_id,client_upload_id,storage_config_id,provider,
    object_ref,original_name,media_type,byte_size,sha256,client_sha256,is_animated,state,created_at,shared_object_id,sticker_file_id)
SELECT sqlc.arg(sender_id),sqlc.arg(target_id),sqlc.arg(membership_id),sqlc.arg(internal_id),a.storage_config_id,a.provider,
    a.object_ref,a.original_name,a.media_type,a.byte_size,a.sha256,a.client_sha256,a.is_animated,'bound',a.created_at,coalesce(a.shared_object_id,a.id),a.sticker_file_id
FROM attachment a WHERE a.id=sqlc.arg(source_id) AND a.state='bound'
RETURNING id;

-- name: FileDetails :many
SELECT a.id,a.original_name,a.media_type,a.byte_size,a.is_animated,a.sticker_file_id,a.state,a.sha256,a.client_sha256
FROM attachment a JOIN message msg ON msg.file_id=a.id AND msg.conversation_id=a.conversation_id
WHERE a.id IN (sqlc.slice('ids'));

-- name: DownloadFile :one
SELECT a.* FROM attachment a JOIN message msg ON msg.file_id=a.id AND msg.conversation_id=a.conversation_id
JOIN conversation_member m ON m.conversation_id=msg.conversation_id
WHERE a.id=? AND m.user_id=? AND m.active=1 AND m.visible_from_seq<=msg.seq;

-- name: GroupFiles :many
WITH files AS (
    SELECT msg.id AS message_id,msg.seq,msg.sender_id,msg.created_at,u.display_name,
           a.id AS file_id,a.original_name,a.byte_size,a.media_type,a.is_animated,a.sticker_file_id,a.state,a.sha256,a.client_sha256,
           CAST(CASE WHEN a.media_type LIKE 'image/%' THEN 'image'
                     WHEN a.media_type LIKE 'video/%' THEN 'video'
                     ELSE 'file' END AS TEXT) AS category
    FROM message msg
    JOIN attachment a ON a.id=msg.file_id AND a.conversation_id=msg.conversation_id
    JOIN chat_user u ON u.id=msg.sender_id
    WHERE msg.conversation_id=sqlc.arg(cid) AND msg.file_id IS NOT NULL
      AND msg.seq>=sqlc.arg(start_seq) AND msg.seq<sqlc.arg(before_seq)
      AND EXISTS (SELECT 1 FROM conversation_member m WHERE m.conversation_id=sqlc.arg(cid)
                  AND m.membership_id=sqlc.arg(viewer_membership) AND m.active=1)
)
SELECT * FROM files WHERE CAST(sqlc.arg(filter) AS TEXT)='all' OR category=sqlc.arg(filter)
ORDER BY seq DESC LIMIT sqlc.arg(page_size);

-- name: ExpiredFile :one
SELECT * FROM attachment a
WHERE (a.state='ready' AND a.expires_at<=sqlc.arg(now_ms)) OR (a.state IN ('uploading','deleting') AND a.lease_until<=sqlc.arg(now_ms))
ORDER BY a.id LIMIT 1;

-- name: ClaimExpiredFile :execrows
UPDATE attachment SET state='deleting',lease_until=sqlc.arg(until),lease_token=sqlc.arg(token)
WHERE id=sqlc.arg(id) AND object_ref=sqlc.arg(original) AND
 ((state='ready' AND expires_at<=sqlc.arg(now_ms)) OR (state IN ('uploading','deleting') AND lease_until<=sqlc.arg(now_ms)));

-- name: PendingUploadRefs :many
SELECT object_ref FROM attachment WHERE state IN ('uploading','deleting')
UNION ALL SELECT object_ref FROM avatar WHERE lease_until IS NOT NULL;

-- name: ExtendFileLease :exec
UPDATE attachment SET lease_until=sqlc.arg(until),object_ref=sqlc.arg(progress)
WHERE id=sqlc.arg(id) AND state='uploading' AND object_ref=sqlc.arg(original) AND lease_until<=sqlc.arg(now_ms);

-- name: DeleteFileRecord :exec
UPDATE attachment SET state='deleted',lease_until=NULL,lease_token=NULL,object_ref='{}'
WHERE id=? AND state='deleting' AND lease_token=?;

-- name: HasOtherFileReference :one
SELECT EXISTS (
    SELECT 1 FROM attachment current JOIN attachment other
        ON coalesce(other.shared_object_id,other.id)=coalesce(current.shared_object_id,current.id)
    WHERE current.id=sqlc.arg(id) AND other.id!=current.id AND other.state IN ('bound','deleting')
);

-- name: ForgetPurgedDirectFile :exec
DELETE FROM attachment WHERE attachment.id=? AND attachment.state='deleted' AND EXISTS (
    SELECT 1 FROM conversation c JOIN conversation_member m ON m.conversation_id=c.id
    WHERE c.id=attachment.conversation_id AND c.kind='direct' AND m.user_id=attachment.uploader_id
    AND (m.active=0 OR m.read_only=1 OR m.membership_id!=attachment.membership_id)
);
