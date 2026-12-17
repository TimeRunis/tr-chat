-- name: PublishedSticker :one
SELECT id FROM sticker_file WHERE sha256=? AND lease_until IS NULL;

-- name: ReserveSticker :one
INSERT INTO sticker_file(sha256,storage_config_id,provider,object_ref,media_type,byte_size,is_animated,lease_until)
VALUES(?,?,?,?,?,?,?,?) RETURNING id;

-- name: PublishSticker :execrows
UPDATE sticker_file SET object_ref=?,lease_until=NULL
WHERE id=? AND lease_until=sqlc.arg(reserved) AND lease_until>sqlc.arg(now_ms);

-- name: AbandonSticker :exec
UPDATE sticker_file SET lease_until=0 WHERE id=? AND lease_until=sqlc.arg(reserved);

-- name: StickerCount :one
SELECT count(*) FROM sticker_favorite WHERE user_id=?;

-- name: ExistingFavorite :one
SELECT * FROM sticker_favorite WHERE user_id=? AND sticker_file_id=?;

-- name: AddFavorite :one
INSERT INTO sticker_favorite(user_id,sticker_file_id,created_at) VALUES(?,?,?) RETURNING *;

-- name: ListStickers :many
SELECT f.id,f.created_at,s.media_type,s.byte_size,s.is_animated,s.sha256
FROM sticker_favorite f JOIN sticker_file s ON s.id=f.sticker_file_id
WHERE f.user_id=? AND f.id<sqlc.arg(before_id) AND s.lease_until IS NULL
ORDER BY f.id DESC LIMIT sqlc.arg(page_size);

-- name: DownloadSticker :one
SELECT s.* FROM sticker_favorite f JOIN sticker_file s ON s.id=f.sticker_file_id
WHERE f.user_id=? AND f.id=? AND s.lease_until IS NULL;

-- name: RecordOriginalDigest :exec
UPDATE attachment SET sha256=sqlc.arg(digest)
WHERE state='bound' AND coalesce(shared_object_id,id)=CAST(sqlc.arg(object_id) AS INTEGER)
    AND sha256 IS NULL;

-- name: RemoveFavorites :execrows
DELETE FROM sticker_favorite WHERE user_id=? AND id IN (sqlc.slice('ids'));

-- name: SendSticker :one
INSERT INTO attachment(uploader_id,conversation_id,membership_id,client_upload_id,storage_config_id,provider,
    object_ref,original_name,media_type,byte_size,sha256,is_animated,state,created_at,sticker_file_id)
SELECT f.user_id,sqlc.arg(target_id),sqlc.arg(membership_id),sqlc.arg(internal_id),s.storage_config_id,s.provider,
    s.object_ref,'sticker.'||substr(s.media_type,7),s.media_type,s.byte_size,s.sha256,s.is_animated,'bound',sqlc.arg(created_at),s.id
FROM sticker_favorite f JOIN sticker_file s ON s.id=f.sticker_file_id
WHERE f.id=sqlc.arg(favorite_id) AND f.user_id=sqlc.arg(sender_id) AND s.lease_until IS NULL
RETURNING id;

-- name: ExpiredSticker :one
SELECT * FROM sticker_file WHERE lease_until<=sqlc.arg(now_ms)
    OR (lease_until IS NULL AND unfavorited_at<=sqlc.arg(cutoff))
LIMIT 1;

-- name: ClaimSticker :execrows
UPDATE sticker_file SET lease_until=sqlc.arg(until),unfavorited_at=NULL
WHERE id=sqlc.arg(id) AND (lease_until<=sqlc.arg(now_ms)
    OR (lease_until IS NULL AND unfavorited_at<=sqlc.arg(cutoff)));

-- name: StickerMessages :many
SELECT m.id,m.conversation_id FROM attachment a JOIN message m ON m.file_id=a.id
WHERE a.sticker_file_id=? AND a.state='bound' ORDER BY m.id;

-- name: InvalidateSticker :exec
UPDATE attachment SET state='deleted',object_ref='{}'
WHERE sticker_file_id=? AND state='bound';

-- name: ForgetSticker :exec
DELETE FROM sticker_file WHERE id=? AND lease_until=?;
