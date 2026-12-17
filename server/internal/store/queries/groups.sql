-- name: CreateGroup :one
INSERT INTO conversation(kind,title,creator_id,client_request_id,creation_digest,created_at,last_activity_at,history_limit,join_policy)
VALUES ('group',?,?,?,?,?,?,?,?) RETURNING id;

-- name: GroupActor :one
SELECT m.role,m.membership_id,m.visible_from_seq,c.history_limit,c.join_policy,c.latest_seq
FROM conversation_member m JOIN conversation c ON c.id=m.conversation_id
WHERE m.conversation_id=? AND m.user_id=? AND m.active=1
AND c.kind='group' AND c.dissolved_at IS NULL;

-- name: GroupRoster :many
SELECT m.user_id,m.role,m.membership_id,u.display_name,a.id AS avatar_id
FROM conversation_member m JOIN chat_user u ON u.id=m.user_id
LEFT JOIN avatar a ON a.user_id=u.id AND a.state='current' AND a.conversation_id IS NULL
WHERE m.conversation_id=sqlc.arg(cid) AND m.active=1
AND EXISTS (
    SELECT 1 FROM conversation_member viewer JOIN conversation c ON c.id=viewer.conversation_id
    WHERE viewer.conversation_id=sqlc.arg(cid) AND viewer.user_id=sqlc.arg(viewer_id)
      AND viewer.active=1 AND c.kind='group' AND c.dissolved_at IS NULL
)
ORDER BY CASE m.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, m.user_id;

-- name: JoinMember :one
INSERT INTO conversation_member(conversation_id,user_id,membership_id,role,visible_from_seq,joined_seq,read_seq,created_at)
VALUES (sqlc.arg(conversation_id),sqlc.arg(user_id),sqlc.arg(membership_id),sqlc.arg(role),
        sqlc.arg(visible_from_seq),sqlc.arg(latest_seq),sqlc.arg(latest_seq),sqlc.arg(created_at))
ON CONFLICT(conversation_id,user_id) DO UPDATE SET
    membership_id=excluded.membership_id,role=excluded.role,active=1,read_only=0,
    visible_from_seq=excluded.visible_from_seq,joined_seq=excluded.joined_seq,read_seq=excluded.read_seq,
    sent_count=0,sent_at_read=0,created_at=excluded.created_at
WHERE conversation_member.active=0 OR conversation_member.read_only=1 RETURNING membership_id;

-- name: GroupMember :one
SELECT m.user_id,m.role,m.membership_id,u.display_name,a.id AS avatar_id
FROM conversation_member m JOIN chat_user u ON u.id=m.user_id
LEFT JOIN avatar a ON a.user_id=u.id AND a.state='current' AND a.conversation_id IS NULL
WHERE m.conversation_id=? AND m.user_id=? AND m.active=1;

-- name: RenameGroup :exec
UPDATE conversation SET title=? WHERE id=? AND kind='group' AND dissolved_at IS NULL;

-- name: SetGroupHistory :exec
UPDATE conversation SET history_limit=? WHERE id=? AND kind='group' AND dissolved_at IS NULL;

-- name: ChangeGroupRole :exec
UPDATE conversation_member SET role=?
WHERE conversation_id=? AND user_id=? AND active=1 AND role!='owner';

-- name: RemoveGroupMember :exec
UPDATE conversation_member SET active=0
WHERE conversation_id=? AND user_id=? AND active=1 AND role!='owner';

-- name: DissolveGroup :exec
UPDATE conversation SET dissolved_at=? WHERE id=? AND kind='group' AND dissolved_at IS NULL;

-- name: DeactivateGroup :exec
UPDATE conversation_member SET active=0 WHERE conversation_id=? AND active=1;

-- name: EnqueueGroupChanges :exec
INSERT INTO outbox_event(event_type,resource_id,recipient_id,membership_id,available_at,created_at)
SELECT 'conversation.changed',conversation_id,user_id,membership_id,sqlc.arg(event_time),sqlc.arg(event_time)
FROM conversation_member WHERE conversation_id=sqlc.arg(cid) AND active=1;
