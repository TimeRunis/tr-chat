-- user_id records the uploader. A NULL conversation_id denotes a personal avatar.
ALTER TABLE user_avatar RENAME TO avatar;
ALTER TABLE avatar ADD COLUMN conversation_id INTEGER REFERENCES conversation(id);
DROP INDEX one_avatar_per_user;
CREATE UNIQUE INDEX one_avatar_per_user ON avatar(user_id)
WHERE state='current' AND conversation_id IS NULL;
CREATE UNIQUE INDEX one_avatar_per_group ON avatar(conversation_id)
WHERE state='current' AND conversation_id IS NOT NULL;
