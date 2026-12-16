package httpapi_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/google/uuid"
)

func TestMissingFileInvalidatesEveryReference(t *testing.T) {
	dir := t.TempDir()
	f := withStorage(t, dir, "disk")
	aid, a := f.user(t, "alice")
	bid, b := f.user(t, "bob")
	ws := f.socket(t, b)
	base, mid := uploadGroup(t, f, a)
	inv := f.request(t, "POST", base+"/invitations", a, object{"membershipId": mid, "userId": bid}, 200)
	read(t, ws, "invitation.changed")
	f.decide(t, b, inv, "accept", 200)
	read(t, ws, "invitation.changed")
	read(t, ws, "conversation.changed")
	msg := f.sendAttachment(t, a, base, mid, "content")
	read(t, ws, "message.created")
	src := msg["file"].(object)["fileId"].(string)
	target, dest := uploadGroup(t, f, b)
	read(t, ws, "conversation.changed")
	req := forwardBody(dest, src)
	copyMsg := f.request(t, "POST", target+"/messages/forward", b, req, 200)
	read(t, ws, "message.created")
	dst := copyMsg["file"].(object)["fileId"].(string)
	content := "/api/v1/files/" + dst + "/content"
	checkUsage := func(want int64) {
		t.Helper()
		for _, id := range []string{aid, bid} {
			uid, _ := strconv.ParseInt(id, 10, 64)
			if used, err := f.db.Read.StorageUsage(t.Context(), uid); err != nil || used != want {
				t.Fatal(id, used, err)
			}
		}
	}
	checkUsage(7)
	keys, err := filepath.Glob(filepath.Join(dir, "disk", "files", "*", "*", "*"))
	if err != nil || len(keys) != 1 {
		t.Fatal(keys, err)
	}
	if err := os.Remove(keys[0]); err != nil {
		t.Fatal(err)
	}
	f.request(t, "GET", content, a, nil, 404)
	checkUsage(7)
	if got := f.request(t, "GET", content, b, nil, 410); got["code"] != "FILE_INVALID" {
		t.Fatal(got)
	}
	checkUsage(0)
	for _, tc := range []struct {
		base string
		msg  object
	}{{base, msg}, {target, copyMsg}} {
		tc.msg["changeSeq"] = "1"
		tc.msg["file"].(object)["isInvalid"] = true
		if event := read(t, ws, "message.file_invalidated"); !reflect.DeepEqual(event["message"], tc.msg) {
			t.Fatal(event, tc.msg)
		}
		for _, endpoint := range []string{"/messages", "/messages/changes?afterChangeSeq=0"} {
			items := f.request(t, "GET", tc.base+endpoint, b, nil, 200)["items"].([]any)
			if len(items) != 1 || !reflect.DeepEqual(items[0], tc.msg) {
				t.Fatal(items)
			}
		}
		gallery := f.request(t, "GET", tc.base+"/files", b, nil, 200)["items"].([]any)
		if len(gallery) != 1 || !reflect.DeepEqual(gallery[0].(object)["file"], tc.msg["file"]) {
			t.Fatal(gallery)
		}
	}
	entry := f.request(t, "GET", conversations, a, nil, 200)["items"].([]any)[0].(object)
	if entry["latestChangeSeq"] != "1" || !reflect.DeepEqual(entry["lastMessage"], msg) {
		t.Fatal(entry)
	}
	f.request(t, "GET", content, a, nil, 404)
	for _, id := range []string{src, dst} {
		for _, suffix := range []string{"/content", "/thumbnail"} {
			f.request(t, "GET", "/api/v1/files/"+id+suffix, b, nil, 410)
		}
		f.request(t, "POST", target+"/messages/forward", b, forwardBody(dest, id), 410)
	}
	if got := f.request(t, "POST", target+"/messages/forward", b, req, 200); !reflect.DeepEqual(got, copyMsg) {
		t.Fatal("retry should return the current version", got)
	}
	f.request(t, "POST", target+"/messages/"+copyMsg["messageId"].(string)+"/recall", b, object{"membershipId": dest}, 200)
	read(t, ws, "message.recalled")
	f.request(t, "GET", content, b, nil, 404)
}

type remoteMissing struct {
	*remoteStore
	probes int
}

func (d *remoteMissing) Link(context.Context, storage.Ref, int64) (string, error) {
	return "", &storage.LinkError{Stage: "metadata", Status: 404, Reason: "unexpected_status"}
}

func (d *remoteMissing) Exists(context.Context, storage.Ref) (bool, error) {
	d.probes++
	switch d.probes {
	case 1:
		return false, context.DeadlineExceeded
	case 2:
		return true, nil
	default:
		return false, nil
	}
}

func TestOnlyConfirmedMissingSharePointFileIsInvalid(t *testing.T) {
	driver := &remoteMissing{remoteStore: &remoteStore{ready: true, typ: "video/mp4"}}
	f := withFileBackend(t, t.TempDir(), "office", "", officeConfig(), driver)
	_, token := f.user(t, "owner")
	base, mid := uploadGroup(t, f, token)
	u := f.request(t, "POST", base+"/uploads", token, object{
		"clientUploadId": uuid.NewString(), "membershipId": mid, "name": "clip.mp4", "mediaType": "video/mp4", "size": "8",
	}, 200)
	f.request(t, "POST", u["completeUrl"].(string), token, nil, 200)
	f.request(t, "POST", base+"/messages", token, object{
		"membershipId": mid, "clientMessageId": uuid.NewString(), "type": "file", "fileId": u["fileId"],
	}, 200)
	path := "/api/v1/files/" + u["fileId"].(string) + "/content"
	for _, status := range []int{503, 503, 410, 410} {
		f.request(t, "GET", path, token, nil, status)
	}
	if driver.probes != 3 {
		t.Fatal(driver.probes)
	}
}
