package storage

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRetentionScheduleInStorageZone(t *testing.T) {
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	s := Stores{Retention: RetentionConfig{RunAt: "03:15"}, paths: objectPaths{zone: zone}}
	due := time.Date(2026, 12, 17, 19, 15, 0, 0, time.UTC)
	if got := s.NextRetention(due.Add(-time.Second)); !got.Equal(due) {
		t.Fatal(got)
	}
	if got := s.NextRetention(due); !got.Equal(due.Add(24 * time.Hour)) {
		t.Fatal(got)
	}
}

func TestLocalMissingRootIsNotMissingFile(t *testing.T) {
	dir := t.TempDir()
	l := local{dir: filepath.Join(dir, "disk")}
	ref := Ref{Key: uuid.NewString()}
	if _, err := l.Exists(t.Context(), ref); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.Mkdir(l.dir, 0700); err != nil {
		t.Fatal(err)
	}
	if exists, err := l.Exists(t.Context(), ref); err != nil || exists {
		t.Fatal(exists, err)
	}
}

func TestSharePointExistenceProbe(t *testing.T) {
	for _, tc := range []struct {
		name            string
		status, folder  int
		body            string
		exists, wantErr bool
	}{
		{"exists", 200, 0, `{"id":"item"}`, true, false},
		{"missing", 404, 200, "", false, false},
		{"hidden drive", 404, 404, "", false, true},
		{"denied", 403, 0, "", false, true},
		{"unavailable", 500, 0, "", false, true},
		{"wrong item", 200, 0, `{"id":"other"}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			folder := false
			g := mockGraph(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "login.microsoftonline.com" {
					return reply(200, `{"access_token":"mock","expires_in":3600}`), nil
				}
				if r.Method != http.MethodGet {
					t.Fatal(r.Method)
				}
				switch {
				case strings.HasSuffix(r.URL.Path, "/items/item") && r.URL.Query().Get("$select") == "id":
					return reply(tc.status, tc.body), nil
				case strings.HasSuffix(r.URL.Path, "/items/folder") && tc.folder != 0:
					folder = true
					return reply(tc.folder, `{"id":"folder","folder":{}}`), nil
				default:
					t.Fatalf("unexpected request %s", r.URL.Path)
					return nil, nil
				}
			})
			exists, err := g.Exists(t.Context(), Ref{Key: uuid.NewString(), Item: "item"})
			if exists != tc.exists || (err != nil) != tc.wantErr || folder != (tc.folder != 0) {
				t.Fatal(exists, folder, err)
			}
		})
	}
}
