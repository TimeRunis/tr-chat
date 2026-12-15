-- name: JoinTarget :one
SELECT c.id,c.title,c.join_policy,c.latest_seq,c.history_limit,m.membership_id,r.id AS pending_id
FROM conversation c
LEFT JOIN conversation_member m ON m.conversation_id=c.id AND m.user_id=sqlc.arg(uid) AND m.active=1
LEFT JOIN group_join_request r ON r.conversation_id=c.id AND r.applicant_id=sqlc.arg(uid) AND r.state='pending'
WHERE c.id=sqlc.arg(cid) AND c.kind='group' AND c.dissolved_at IS NULL;

-- name: SetJoinPolicy :exec
UPDATE conversation SET join_policy=? WHERE id=? AND kind='group' AND dissolved_at IS NULL;

-- name: PreviousJoin :one
SELECT * FROM group_join_request WHERE applicant_id=? AND client_request_id=?;

-- name: InsertJoin :one
INSERT INTO group_join_request(conversation_id,applicant_id,client_request_id,message,state,joined_membership,created_at,resolved_at)
VALUES (?,?,?,?,?,?,?,?) RETURNING *;

-- name: ReviewTarget :one
SELECT * FROM group_join_request WHERE conversation_id=? AND id=?;

-- name: ResolveJoin :one
UPDATE group_join_request SET state=?,reviewer_id=?,remark=?,joined_membership=?,resolved_at=?
WHERE id=? AND state='pending' RETURNING *;

-- name: CancelJoins :exec
UPDATE group_join_request SET state='cancelled',resolved_at=?
WHERE conversation_id=? AND state='pending' AND (applicant_id=sqlc.arg(applicant) OR sqlc.arg(applicant)=0);

-- name: CancelGroupInvite :exec
UPDATE conversation_invitation SET state='cancelled',resolved_at=?
WHERE conversation_id=? AND invitee_id=? AND state='pending';

-- name: PendingJoins :many
SELECT sqlc.embed(r),u.display_name,a.id AS avatar_id
FROM group_join_request r JOIN chat_user u ON u.id=r.applicant_id
LEFT JOIN avatar a ON a.user_id=u.id AND a.conversation_id IS NULL AND a.state='current'
WHERE r.conversation_id=sqlc.arg(cid) AND r.state='pending' AND r.id>sqlc.arg(cursor)
AND EXISTS (SELECT 1 FROM conversation_member m WHERE m.conversation_id=sqlc.arg(cid)
    AND m.user_id=sqlc.arg(uid) AND m.active=1 AND m.role IN ('owner','admin'))
ORDER BY r.id LIMIT sqlc.arg(page_size);

-- name: MyJoins :many
SELECT sqlc.embed(r),c.title,m.membership_id AS current_membership
FROM group_join_request r JOIN conversation c ON c.id=r.conversation_id
LEFT JOIN conversation_member m ON m.conversation_id=r.conversation_id AND m.user_id=r.applicant_id AND m.active=1
WHERE r.applicant_id=sqlc.arg(uid) AND r.id<sqlc.arg(cursor)
ORDER BY r.id DESC LIMIT sqlc.arg(page_size);

-- name: JoinNotice :one
SELECT r.conversation_id,r.state FROM group_join_request r WHERE r.id=sqlc.arg(id)
AND (r.applicant_id=sqlc.arg(uid) OR EXISTS (
    SELECT 1 FROM conversation_member m WHERE m.conversation_id=r.conversation_id AND m.user_id=sqlc.arg(uid)
    AND m.membership_id=sqlc.arg(membership) AND m.active=1 AND m.role IN ('owner','admin')
));
