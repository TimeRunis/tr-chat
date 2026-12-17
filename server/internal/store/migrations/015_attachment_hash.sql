-- Only server-computed digests belong in sha256.
ALTER TABLE attachment ADD COLUMN client_sha256 TEXT
    CHECK(client_sha256 IS NULL OR (length(client_sha256)=64 AND client_sha256 NOT GLOB '*[^0-9a-f]*'));
