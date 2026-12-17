-- name: AdvanceChange :one
UPDATE conversation SET latest_change_seq=latest_change_seq+1 WHERE id=? RETURNING latest_change_seq;

-- name: EditMessage :one
UPDATE message SET body=?,edited_at=?,change_seq=? WHERE id=? AND recalled_at IS NULL AND kind='text'
RETURNING *;

-- name: RecallMessage :one
UPDATE message SET kind='text',body='',file_id=NULL,edited_at=NULL,recalled_at=?,recalled_by=?,change_seq=?
WHERE id=? AND recalled_at IS NULL RETURNING *;

-- name: RetireAttachment :execrows
-- An expired attachment may already be in the cleanup worker's hands.
UPDATE attachment SET state=CASE WHEN sticker_file_id IS NOT NULL THEN 'deleted' WHEN state='bound' THEN 'deleting' ELSE state END,
    object_ref=CASE WHEN sticker_file_id IS NOT NULL THEN '{}' ELSE object_ref END,
    lease_until=CASE WHEN state='bound' AND sticker_file_id IS NULL THEN 0 ELSE lease_until END
WHERE id=? AND state IN ('bound','deleting','deleted');

-- name: MessageChanges :many
SELECT msg.* FROM message msg
WHERE msg.conversation_id=sqlc.arg(cid) AND msg.seq>=sqlc.arg(start_seq)
AND msg.change_seq>0 AND msg.change_seq>sqlc.arg(after_change)
AND EXISTS (SELECT 1 FROM conversation_member m WHERE m.conversation_id=sqlc.arg(cid)
    AND m.membership_id=sqlc.arg(viewer_membership) AND m.active=1)
ORDER BY msg.change_seq LIMIT sqlc.arg(page_size);

-- name: MessageRoles :one
SELECT actor.role AS actor_role, sender.role AS sender_role
FROM conversation c JOIN conversation_member actor ON actor.conversation_id=c.id
JOIN conversation_member sender ON sender.conversation_id=c.id
WHERE c.id=sqlc.arg(cid) AND c.kind='group' AND c.dissolved_at IS NULL
AND actor.user_id=sqlc.arg(actor_id) AND actor.active=1 AND sender.user_id=sqlc.arg(sender_id);
