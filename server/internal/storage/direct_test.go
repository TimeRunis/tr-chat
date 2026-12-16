package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestTransferPolicyAndSize(t *testing.T) {
	for raw, want := range map[string]Size{`" 10 MB"`: 10 << 20, `"12KiB"`: 12 << 10, `"1gb"`: 1 << 30, `"0B"`: 0, "250": 250} {
		var n Size
		if err := json.Unmarshal([]byte(raw), &n); err != nil || n != want {
			t.Fatal(raw, n, err)
		}
	}
	for _, raw := range []string{`"10"`, `"12.5mb"`, `"-1TB"`, `"8388608TB"`, `"1MBps"`, "null", "-1"} {
		var n Size
		if json.Unmarshal([]byte(raw), &n) == nil {
			t.Fatal(raw)
		}
	}
	var local, remote TransferPolicy
	if local.resolve("local") != nil || local.UsesDirect(1) || remote.resolve("sharepoint") != nil || !remote.UsesDirect(1) {
		t.Fatal(local, remote)
	}
	for _, p := range []TransferPolicy{{Mode: Auto}, {Mode: "unknown"}} {
		if p.resolve("sharepoint") == nil {
			t.Fatal(p)
		}
	}
	p := TransferPolicy{Mode: Auto, DirectThreshold: 10 << 20}
	if p.resolve("local") == nil || p.resolve("sharepoint") != nil || p.UsesDirect((10<<20)-1) || !p.UsesDirect(10<<20) || !p.UsesDirect(11<<20) {
		t.Fatal(p)
	}
}

func TestSharePointDirectMetadataAndRange(t *testing.T) {
	key := uuid.NewString() + ".png"
	const root = "/v1.0/drives/drive/items/"
	ctx := t.Context()
	const up = "https://office.example/up"
	url := "https://office.example/down"
	available, partial := false, true
	expires := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	g := mockGraph(t, func(r *http.Request) (*http.Response, error) {
		switch r.Method + " " + r.URL.Path {
		case "POST /tenant/oauth2/v2.0/token":
			return reply(200, `{"access_token":"mock","expires_in":3600}`), nil
		case "POST " + root + "folder:/" + key + ":/createUploadSession":
			return reply(200, fmt.Sprintf(`{"uploadUrl":%q,"expirationDateTime":%q}`, up, expires)), nil
		case "GET " + root + "folder:/" + key:
			if r.URL.Query().Has("$select") {
				t.Fatal("upload inspection must request the default driveItem")
			}
			if !available {
				return reply(404, ""), nil
			}
			return reply(200, fmt.Sprintf(`{"id":"stored","name":%q,"size":8,"file":{"mimeType":"image/png"},"image":{"width":512,"height":512}}`, key)), nil
		case "GET " + root + "stored":
			return reply(200, fmt.Sprintf(`{"id":"stored","size":8,"@microsoft.graph.downloadUrl":%q}`, url)), nil
		case "GET " + root + "stored/thumbnails":
			return reply(200, `{"value":[{"c480x480":{"url":"https://office.example/thumbnail"}}]}`), nil
		case "GET " + root + "stored/content":
			res := reply(302, "")
			res.Header.Set("Location", url)
			return res, nil
		case "GET /down":
			if r.Header.Get("Range") != "bytes=3-5" {
				t.Fatal(r.Header)
			}
			if !partial {
				return reply(200, "abcdefgh"), nil
			}
			res := reply(206, "def")
			res.Header.Set("Content-Range", "bytes 3-5/8")
			return res, nil
		}
		t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		return nil, nil
	})
	s, err := g.Begin(ctx, key)
	if err != nil || s.URL != up || s.ChunkSize != ChunkSize {
		t.Fatal(s, err)
	}
	if _, err = g.Inspect(ctx, key, 8); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	available = true
	if _, err = g.Inspect(ctx, key, 9); !errors.Is(err, ErrMismatch) {
		t.Fatal(err)
	}
	meta, err := g.Inspect(ctx, key, 8)
	if err != nil || meta.MediaType != "image/png" || meta.Width != 512 || meta.Height != 512 || meta.Ref.Item != "stored" || meta.Ref.Session != nil {
		t.Fatal(meta, err)
	}
	if got, err := g.Link(ctx, meta.Ref, 8); err != nil || got != url {
		t.Fatal(got, err)
	}
	if got, err := g.ThumbnailLink(ctx, meta.Ref, 480); err != nil || !strings.HasSuffix(got, "/thumbnail") {
		t.Fatal(got, err)
	}
	body, err := g.OpenRange(ctx, meta.Ref, 8, 3, 3)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(body)
	body.Close()
	if err != nil || string(data) != "def" {
		t.Fatal(data, err)
	}
	partial = false
	if _, err := g.OpenRange(ctx, meta.Ref, 8, 3, 3); err == nil {
		t.Fatal("accepted full response for range")
	}
	url = "http://office.example/invalid"
	if _, err := g.Link(ctx, meta.Ref, 8); err == nil {
		t.Fatal("accepted invalid URL")
	}
}

func TestSharePointDirectLink(t *testing.T) {
	const item = "/v1.0/drives/drive/items/stored"
	const link = "https://office.example/download?sig=opaque%2Bvalue%3D&v=2"
	const metadata = `{"id":"stored","size":8}`
	ref := Ref{Item: "stored", Key: "videos/" + uuid.NewString() + ".mp4"}
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		redirect int
		location string
		ok       bool
	}{
		{"annotation", 200, `{"id":"stored","size":8,"@microsoft.graph.downloadUrl":"` + link + `"}`, 0, "", true},
		{"redirect", 200, metadata, 302, link, true},
		{"temporary redirect", 200, metadata, 307, link, true},
		{"forbidden", 403, "sensitive response", 0, "", false},
		{"wrong item", 200, `{"id":"other","size":8}`, 0, "", false},
		{"wrong size", 200, `{"id":"stored","size":9}`, 0, "", false},
		{"invalid metadata", 200, "bad json", 0, "", false},
		{"unsafe annotation", 200, `{"id":"stored","size":8,"@microsoft.graph.downloadUrl":"http://office.example/private"}`, 0, "", false},
		{"unsafe redirect", 200, metadata, 302, "http://office.example/private", false},
		{"empty redirect", 200, metadata, 302, "", false},
		{"blocked", 200, metadata, 403, "", false},
		{"unexpected body", 200, metadata, 200, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var metadataCalls, contentCalls int
			g := mockGraph(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/tenant/oauth2/v2.0/token":
					return reply(200, `{"access_token":"mock","expires_in":3600}`), nil
				case item:
					metadataCalls++
					if r.URL.Query().Has("$select") {
						// Observed on SharePoint video items, even with the URL selected.
						return reply(200, metadata), nil
					}
					return reply(tc.status, tc.body), nil
				case item + "/content":
					contentCalls++
					res := reply(tc.redirect, "sensitive response")
					res.Header.Set("Location", tc.location)
					return res, nil
				default:
					t.Fatal("direct download must not follow the signed URL")
					return nil, nil
				}
			})
			got, err := g.Link(t.Context(), ref, 8)
			if (err == nil) != tc.ok || tc.ok && got != link || !tc.ok && got != "" {
				t.Fatalf("unexpected direct link result, error = %v", err)
			}
			wantContentCalls := 0
			if tc.redirect != 0 {
				wantContentCalls = 1
			}
			if metadataCalls != 1 || contentCalls != wantContentCalls {
				t.Fatalf("metadata calls = %d, content calls = %d", metadataCalls, contentCalls)
			}
			if err != nil {
				detail, ok := errors.AsType[*LinkError](err)
				if !ok || detail.Reason == "" || strings.Contains(err.Error(), "office.example") || strings.Contains(err.Error(), "sensitive") {
					t.Fatal("invalid or unsanitized error")
				}
			}
		})
	}
}

// Simulate two lost PUT responses. The first request stores a single fragment.
// A restarted transfer must not resend that fragment or create a second object.
func TestSharePointResumeAcrossLostResponses(t *testing.T) {
	ctx := t.Context()
	size := ChunkSize + 77
	data := make([]byte, size)
	data[ChunkSize] = 42
	saved := Ref{Key: uuid.NewString(), ProxyID: uuid.NewString(), Offset: size}
	expires := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	sessions, puts := 0, 0
	var committed int64
	g := mockGraph(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "login.microsoftonline.com":
			return reply(200, `{"access_token":"mock","expires_in":3600}`), nil
		case "graph.microsoft.com":
			if r.Method == "POST" {
				sessions++
				return reply(200, fmt.Sprintf(`{"uploadUrl":"https://office.example/upload","expirationDateTime":%q}`, expires)), nil
			}
			if r.Method != "GET" || committed != size {
				t.Fatal("unexpected Graph call", r.Method)
			}
			return reply(200, fmt.Sprintf(`{"id":"done","name":%q,"size":%d,"file":{}}`, saved.Key, size)), nil
		case "office.example":
			if r.Method == "GET" {
				if committed == size {
					return reply(404, ""), nil
				}
				return reply(200, fmt.Sprintf(`{"nextExpectedRanges":["%d-"],"expirationDateTime":%q}`, committed, expires)), nil
			}
			if r.Method != "PUT" || saved.Session == nil {
				t.Fatal("missing session checkpoint or unexpected cancellation")
			}
			puts++
			n := min(size-committed, ChunkSize)
			b, err := io.ReadAll(r.Body)
			if err != nil || r.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", committed, committed+n-1, size) || !bytes.Equal(b, data[committed:committed+n]) {
				t.Fatal("wrong fragment", err)
			}
			committed += n
			return nil, io.ErrUnexpectedEOF
		}
		t.Fatal(r.URL.Host)
		return nil, nil
	})
	send := func() (Ref, error) {
		return g.PutResumable(ctx, saved, bytes.NewReader(data), size, func(s UploadSession) error { saved.Session = &s; return nil })
	}
	for range 2 {
		if _, err := send(); err == nil {
			t.Fatal("expected interrupted response")
		}
	}
	ref, err := send()
	if err != nil || ref.Item != "done" || ref.Session != nil || ref.ProxyID != "" || sessions != 1 || puts != 2 || committed != size {
		t.Fatal(ref, err, sessions, puts, committed)
	}
}
