package storage

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (rt roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

func reply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
}
func mockGraph(t *testing.T, handle roundTrip) *graph {
	t.Helper()
	t.Setenv("CHAT_TEST_SECRET", "fixture")
	g, err := newGraph(Backend{Tenant: "tenant", Client: "client", SecretEnv: "CHAT_TEST_SECRET", Drive: "drive", Folder: "folder"})
	if err != nil {
		t.Fatal(err)
	}
	g.client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "graph.microsoft.com" {
			if r.Header.Get("Authorization") != "Bearer mock" {
				t.Fatal("invalid Graph authentication")
			}
		} else if r.Header.Get("Authorization") != "" {
			t.Fatal("authorization forwarded outside Graph")
		}
		if r.URL.Scheme != "https" {
			t.Fatal("insecure graph connection")
		}
		return handle(r)
	})
	return g
}
func TestSharePointSimpleUploadAndDownload(t *testing.T) {
	key := uuid.NewString()
	auth, puts, deleted := 0, 0, false
	g := mockGraph(t, func(r *http.Request) (*http.Response, error) {
		switch r.Method + " " + r.URL.Path {
		case "POST /tenant/oauth2/v2.0/token":
			auth++
			if r.FormValue("grant_type") != "client_credentials" || r.FormValue("scope") != "https://graph.microsoft.com/.default" || r.FormValue("client_id") != "client" || r.FormValue("client_secret") != "fixture" {
				t.Fatal("bad token request")
			}
			return reply(200, `{"access_token":"mock","expires_in":3600}`), nil
		case "PUT /v1.0/drives/drive/items/folder:/" + key + ":/content":
			puts++
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != "hello" || r.ContentLength != 5 {
				t.Fatal("wrong body")
			}
			if puts == 1 {
				res := reply(429, "")
				res.Header.Set("Retry-After", "0")
				return res, nil
			}
			return reply(201, `{"id":"stored","size":5,"eTag":"v1"}`), nil
		case "GET /v1.0/drives/drive/items/stored/content":
			res := reply(302, "")
			res.Header.Set("Location", "https://tenant.sharepoint.com/private")
			return res, nil
		case "GET /private":
			return reply(200, "hello"), nil
		case "DELETE /v1.0/drives/drive/items/stored":
			deleted = true
			return reply(204, ""), nil
		default:
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
		return nil, nil
	})
	ctx := t.Context()
	ref, err := g.Put(ctx, key, strings.NewReader("hello"), 5)
	if err != nil || ref.Item != "stored" || ref.ETag != "v1" {
		t.Fatal(ref, err)
	}
	file, err := g.Open(ctx, ref, 5)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if b, err := io.ReadAll(file); err != nil || string(b) != "hello" {
		t.Fatal(err)
	}
	if err := g.Delete(ctx, ref); err != nil || !deleted || auth != 1 || puts != 2 {
		t.Fatal(auth, puts, deleted, err)
	}
}
func TestSharePointUploadSession(t *testing.T) {
	for _, failed := range []bool{false, true} {
		key := uuid.NewString()
		size := chunkSize + 31
		body := make([]byte, size)
		body[chunkSize] = 1
		var pos int64
		cancelled := false
		g := mockGraph(t, func(r *http.Request) (*http.Response, error) {
			switch r.URL.Host {
			case "login.microsoftonline.com":
				return reply(200, `{"access_token":"mock","expires_in":3600}`), nil
			case "graph.microsoft.com":
				if r.URL.Path != "/v1.0/drives/drive/items/folder:/"+key+":/createUploadSession" || r.Method != "POST" {
					t.Fatal(r.URL.Path)
				}
				return reply(200, `{"uploadUrl":"https://tenant.sharepoint.com/upload"}`), nil
			case "tenant.sharepoint.com":
				if r.Method == "DELETE" {
					cancelled = true
					return reply(204, ""), nil
				}
				end := min(pos+chunkSize, size)
				if r.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", pos, end-1, size) || r.ContentLength != end-pos || r.Method != "PUT" {
					t.Fatal("incorrect chunk range")
				}
				data, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Equal(data, body[pos:end]) {
					t.Fatal("bad fragment")
				}
				pos = end
				if failed {
					return reply(202, `{"nextExpectedRanges":["0-"]}`), nil
				}
				if pos < size {
					return reply(202, fmt.Sprintf(`{"nextExpectedRanges":["%d-"]}`, pos)), nil
				}
				return reply(201, fmt.Sprintf(`{"id":"item","size":%d}`, size)), nil
			}
			t.Fatal("unexpected host")
			return nil, nil
		})
		ref, err := g.Put(t.Context(), key, bytes.NewReader(body), size)
		if failed != (err != nil) || failed != cancelled || !failed && (pos != size || ref.Item != "item") {
			t.Fatal(pos, ref, err, cancelled)
		}
	}
}
