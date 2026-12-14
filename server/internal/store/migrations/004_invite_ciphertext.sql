-- Older invites remain usable by digest. Their plaintext cannot be recovered.
ALTER TABLE registration_invite ADD COLUMN code_ciphertext BLOB;
