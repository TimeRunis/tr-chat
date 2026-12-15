package storage

import (
	"bytes"
	"encoding/json"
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

func TestSharePointJSONSecret(t *testing.T) {
	var b Backend
	if err := json.Unmarshal([]byte(`{"type":"sharepoint","tenantId":"tenant","clientId":"client","driveId":"drive","clientSecret":"test+/=?#&%"}`), &b); err != nil {
		t.Fatal(err)
	}
	g, err := newGraph(b)
	if err != nil {
		t.Fatal(err)
	}
	g.client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "login.microsoftonline.com" || r.FormValue("client_secret") != "test+/=?#&%" {
			t.Fatal("unexpected token request")
		}
		return reply(200, `{"access_token":"mock","expires_in":3600}`), nil
	})
	if token, err := g.access(t.Context()); err != nil || token != "mock" {
		t.Fatal("JSON secret authentication failed", err)
	}
	t.Setenv("CHAT_TEST_EMPTY", "")
	for _, tc := range []struct{ secret, env string }{
		{"", ""}, {"   ", ""}, {"", "CHAT_TEST_EMPTY"}, {b.Secret, "CHAT_TEST_EMPTY"},
	} {
		b.Secret, b.SecretEnv = tc.secret, tc.env
		if _, err := newGraph(b); err == nil || strings.Contains(err.Error(), "test+/=") {
			t.Fatal("missing, ambiguous or exposed secret")
		}
	}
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
		key := "videos/2026/12/15/" + uuid.NewString() + ".mp4"
		size := ChunkSize + 31
		body := make([]byte, size)
		body[ChunkSize] = 1
		var pos int64
		cancelled := false
		g := mockGraph(t, func(r *http.Request) (*http.Response, error) {
			switch r.URL.Host {
			case "login.microsoftonline.com":
				return reply(200, `{"access_token":"mock","expires_in":3600}`), nil
			case "graph.microsoft.com":
				if r.Method == "GET" && r.URL.Path == "/v1.0/drives/drive/items/folder:/videos/2026/12/15" {
					return reply(200, `{"id":"today","folder":{}}`), nil
				}
				if r.URL.Path != "/v1.0/drives/drive/items/folder:/"+key+":/createUploadSession" || r.Method != "POST" {
					t.Fatal(r.URL.Path)
				}
				return reply(200, `{"uploadUrl":"https://tenant.sharepoint.com/upload"}`), nil
			case "tenant.sharepoint.com":
				if r.Method == "DELETE" {
					cancelled = true
					return reply(204, ""), nil
				}
				end := min(pos+ChunkSize, size)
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

func TestSharePointFolderCreation(t *testing.T) {
	const root = "/v1.0/drives/drive/items/folder"
	const dir = "群 头像/7"
	name := uuid.NewString() + ".png"
	key := dir + "/" + name
	var alreadyCreated, cleaned bool
	g := mockGraph(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "login.microsoftonline.com" {
			return reply(200, `{"access_token":"mock","expires_in":3600}`), nil
		}
		if strings.Contains(r.URL.Path, "群 头像") && !strings.Contains(r.URL.EscapedPath(), "%E7%BE%A4%20") {
			t.Fatal("missing segment encoding", r.URL.EscapedPath())
		}
		switch r.Method + " " + r.URL.Path {
		case "GET " + root + ":/" + dir:
			if alreadyCreated {
				return reply(200, `{"id":"nested","folder":{}}`), nil
			}
			return reply(404, ""), nil
		case "GET " + root + ":/群 头像":
			return reply(404, ""), nil
		case "POST " + root + "/children", "POST /v1.0/drives/drive/items/base/children":
			var data map[string]any
			if json.NewDecoder(r.Body).Decode(&data) != nil || data["folder"] == nil || data["@microsoft.graph.conflictBehavior"] != "fail" || r.Header.Get("Content-Type") != "application/json" {
				t.Fatal(data)
			}
			if r.URL.Path == root+"/children" {
				if data["name"] != "群 头像" {
					t.Fatal(data)
				}
				return reply(201, `{"id":"base","folder":{}}`), nil
			}
			if data["name"] != "7" {
				t.Fatal(data)
			}
			alreadyCreated = true
			return reply(409, ""), nil
		case "PUT " + root + ":/" + key + ":/content":
			if !alreadyCreated {
				t.Fatal("directory not ready")
			}
			return reply(201, `{"id":"stored","size":3}`), nil
		case "DELETE " + root + ":/" + key:
			cleaned = true
			return reply(204, ""), nil
		}
		t.Fatal(r.Method, r.URL.Path)
		return nil, nil
	})
	ref, err := g.Put(t.Context(), key, strings.NewReader("png"), 3)
	if err != nil || ref.Key != key || ref.Item != "stored" {
		t.Fatal(ref, err)
	}
	// An interrupted upload may only have a registered key, not a Graph item ID.
	if err := g.Delete(t.Context(), Ref{Key: key}); err != nil || !cleaned {
		t.Fatal(err)
	}
}

func TestSharePointRejectsFileInDirectoryPath(t *testing.T) {
	g := mockGraph(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "login.microsoftonline.com" {
			return reply(200, `{"access_token":"mock","expires_in":3600}`), nil
		}
		if r.Method != "GET" || r.URL.Path != "/v1.0/drives/drive/items/folder:/images" {
			t.Fatal(r.Method, r.URL.Path)
		}
		return reply(200, `{"id":"existing","file":{}}`), nil
	})
	if _, err := g.Put(t.Context(), "images/"+uuid.NewString(), strings.NewReader("x"), 1); err == nil {
		t.Fatal("uploaded through a non-directory")
	}
}
