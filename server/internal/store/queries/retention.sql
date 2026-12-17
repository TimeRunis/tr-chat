-- name: AttachmentObjects :many
-- References share the storage locator and the original upload time. Select
-- one surviving row per object even if the original conversation was purged.
SELECT CAST(coalesce(a.shared_object_id,a.id) AS INTEGER) AS object_id,
       a.storage_config_id,a.provider,a.object_ref,a.created_at
FROM attachment a
WHERE a.state='bound' AND a.sticker_file_id IS NULL AND coalesce(a.shared_object_id,a.id)>CAST(sqlc.arg(after_id) AS INTEGER)
  AND a.created_at<=sqlc.arg(cutoff)
GROUP BY coalesce(a.shared_object_id,a.id)
ORDER BY coalesce(a.shared_object_id,a.id) LIMIT sqlc.arg(batch_size);

-- name: AttachmentMessages :many
SELECT m.id,m.conversation_id FROM attachment a JOIN message m ON m.file_id=a.id
WHERE a.state='bound' AND coalesce(a.shared_object_id,a.id)=CAST(sqlc.arg(object_id) AS INTEGER)
ORDER BY m.id;

-- name: ExpireObject :exec
UPDATE attachment SET state='deleting',lease_until=0
WHERE state='bound' AND coalesce(shared_object_id,id)=CAST(sqlc.arg(object_id) AS INTEGER);

-- name: MarkObjectMissing :exec
UPDATE attachment SET state='deleted',object_ref='{}',lease_token=NULL,lease_until=NULL
WHERE state='bound' AND coalesce(shared_object_id,id)=CAST(sqlc.arg(object_id) AS INTEGER);

-- name: ChangeFileMessage :exec
UPDATE message SET change_seq=? WHERE id=?;
