package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/TimeRunis/tr-chat/server/internal/store/query"
)

func TestUpgradeV12PreservesForwardableFiles(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	legacy, err := sql.Open("sqlite", filepath.Join(dir, "chat.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	files, err := migrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files[:12] {
		b, err := migrations.ReadFile("migrations/" + file.Name())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := legacy.Exec(string(b)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := legacy.Exec(`
	INSERT INTO chat_user(account_key,display_name,password_hash,created_at) VALUES ('alice','Alice','unused',1);
	INSERT INTO conversation(kind,title,creator_id,client_request_id,latest_seq,last_activity_at,created_at)
	    VALUES ('group','files',1,'request',1,1,1);
	INSERT INTO conversation_member(conversation_id,user_id,role,membership_id,visible_from_seq,read_seq,created_at)
	    VALUES (1,1,'owner','member',1,0,1);
	INSERT INTO attachment(uploader_id,conversation_id,membership_id,client_upload_id,storage_config_id,provider,
	    object_ref,original_name,media_type,byte_size,is_animated,state,created_at)
	    VALUES (1,1,'member','upload','disk','local','{"key":"old"}','old.gif','image/gif',42,1,'bound',1);
	INSERT INTO message(conversation_id,seq,sender_id,membership_id,sender_ordinal,client_message_id,request_digest,kind,file_id,created_at)
	    VALUES (1,1,1,'member',1,'client','digest','file',1,1);
	PRAGMA user_version=12;
	CREATE INDEX attachment_live_object ON attachment(id);`); err != nil {
		t.Fatal(err)
	}

	// A failed migration must not leave a half-upgraded schema.
	if err := migrate(ctx, legacy); err == nil {
		t.Fatal("expected index conflict")
	}
	var version int
	if err := legacy.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 12 {
		t.Fatal("failed migration changed schema version", version, err)
	}
	if _, err := legacy.Exec("DROP INDEX attachment_live_object"); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	src, err := db.Read.DownloadFile(ctx, query.DownloadFileParams{ID: 1, UserID: 1})
	if err != nil || !src.IsAnimated || src.SharedObjectID.Valid || src.OriginalName != "old.gif" {
		t.Fatal(src, err)
	}
	if err := db.Write(ctx, func(q *query.Queries) error {
		_, err := q.ForwardAttachment(ctx, query.ForwardAttachmentParams{
			SourceID: src.ID, SenderID: 1, TargetID: 1, MembershipID: "member", InternalID: "forward:1",
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if shared, err := db.Read.HasOtherFileReference(ctx, src.ID); err != nil || !shared {
		t.Fatal("missing reference", err)
	}
	if used, err := db.Read.StorageUsage(ctx, 1); err != nil || used != 42 {
		t.Fatal("wrong quota after migration", used, err)
	}
	if _, err := db.writer.Exec("UPDATE attachment SET shared_object_id=id WHERE id=1"); err == nil {
		t.Fatal("allowed a reference to itself")
	}
}
