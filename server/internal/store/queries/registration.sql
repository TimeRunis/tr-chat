-- name: CreateInvite :one
INSERT INTO registration_invite (code_digest, code_ciphertext, max_uses, expires_at, created_at)
VALUES (?, ?, ?, ?, ?) RETURNING id;

-- name: ListInvites :many
SELECT id, max_uses, used_count, expires_at, revoked_at, created_at, code_digest, code_ciphertext
FROM registration_invite ORDER BY id DESC;

-- name: RevokeInvite :execrows
UPDATE registration_invite SET revoked_at = coalesce(revoked_at, sqlc.arg(revoked_at))
WHERE id = sqlc.arg(id);

-- name: CheckInvite :one
SELECT id FROM registration_invite
WHERE code_digest = ? AND revoked_at IS NULL AND expires_at > ? AND used_count < max_uses;

-- name: ConsumeInvite :execrows
UPDATE registration_invite SET used_count = used_count + 1
WHERE code_digest = ? AND revoked_at IS NULL AND expires_at > ? AND used_count < max_uses;
