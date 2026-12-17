-- name: DirectParty :one
SELECT m.active,c.latest_seq FROM conversation_member m JOIN conversation c ON c.id=m.conversation_id
WHERE m.conversation_id=? AND m.user_id=? AND m.membership_id=? AND c.kind='direct';

-- name: PurgeDirectEvents :exec
DELETE FROM outbox_event
WHERE (event_type IN ('message.created','message.edited','message.recalled','message.file_invalidated')
       AND resource_id IN (SELECT id FROM message WHERE conversation_id=sqlc.arg(cid)))
   OR (event_type='read.updated' AND resource_id=sqlc.arg(cid));

-- name: PurgeDirectMessages :exec
DELETE FROM message WHERE conversation_id=?;

-- name: PurgeDeletedDirectFiles :exec
DELETE FROM attachment WHERE conversation_id=? AND (state='deleted' OR sticker_file_id IS NOT NULL);

-- name: RetireDirectFiles :exec
UPDATE attachment SET state='deleting',expires_at=NULL,
    original_name='',media_type='',sha256=NULL,client_sha256=NULL,is_animated=0,
    lease_token=CASE WHEN state='deleting' THEN lease_token END,
    lease_until=CASE WHEN state='deleting' THEN lease_until ELSE 0 END
WHERE conversation_id=? AND state!='deleted';

-- name: RemoveDirect :exec
UPDATE conversation_member SET active=(user_id!=sqlc.arg(actor)),read_only=(user_id!=sqlc.arg(actor)),
    joined_seq=sqlc.arg(latest),read_seq=sqlc.arg(latest),visible_from_seq=sqlc.arg(latest)+1,
    sent_count=0,sent_at_read=0
WHERE conversation_id=sqlc.arg(cid) AND active=1;
