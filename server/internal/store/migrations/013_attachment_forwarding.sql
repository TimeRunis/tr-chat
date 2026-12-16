-- Originals use their own AUTOINCREMENT id. A forward keeps that stable
-- object identity even if the original direct conversation is purged.
ALTER TABLE attachment ADD COLUMN shared_object_id INTEGER
    CHECK(shared_object_id IS NULL OR (shared_object_id > 0 AND shared_object_id < id));

CREATE INDEX attachment_live_object ON attachment(coalesce(shared_object_id,id))
    WHERE state IN ('bound','deleting');
CREATE INDEX attachment_bound_object ON attachment(coalesce(shared_object_id,id),created_at)
    WHERE state='bound';
CREATE INDEX attachment_user_objects ON attachment(uploader_id,coalesce(shared_object_id,id),byte_size)
    WHERE state!='deleted';
