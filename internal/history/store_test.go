package history

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testStore(t *testing.T) Store {
	t.Helper()
	s := Store{dir: filepath.Join(t.TempDir(), "history")}
	if err := s.Configure(7 * 24 * time.Hour); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestScopeAndOptIn(t *testing.T) {
	a, err := Open("one/../../two", "default")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Open("one/../../two", "other")
	c, _ := Open("two", "default")
	if a == b || a == c || strings.Contains(filepath.Base(a.dir), "..") {
		t.Fatal("unsafe scope")
	}
	s := Store{dir: filepath.Join(t.TempDir(), "disabled")}
	if err := s.Write(t.Context(), time.Now(), []Sample{{Text: "not stored"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created files while disabled")
	}
	if s.Configure(time.Hour) == nil {
		t.Fatal("unexpected retention accepted")
	}
}

func TestRetentionAndReusedNames(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	for i, uid := range []string{"old", "old", "new"} {
		sample := Sample{Pod: Pod{Name: "worker-0", UID: uid, App: "worker", ImageTags: "v1"}, Text: "line " + uid, Lines: 1}
		if err := s.Write(t.Context(), now.Add(time.Duration(i-2)*24*time.Hour), []Sample{sample}); err != nil {
			t.Fatal(err)
		}
	}
	records, err := s.List(t.Context(), now)
	if err != nil || len(records) != 2 || records[0].UID != "new" || len(records[1].Scans) != 2 {
		t.Fatalf("%+v %v", records, err)
	}
	snap := records[1].Scans[0]
	if text, err := snap.Read(); err != nil || text != "line old" || snap.ImageTags != "v1" {
		t.Fatal(text, err)
	}
	if runtime.GOOS != "windows" {
		for _, path := range []string{s.dir, snap.file} {
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm()&0077 != 0 {
				t.Fatalf("permissions %v %v", info, err)
			}
		}
	}
	if err = s.Configure(24 * time.Hour); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.List(t.Context(), now); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	if _, err := snap.Read(); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expired file still present", err)
	}
	if err = s.Configure(0); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.List(t.Context(), now); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

func TestBoundedReadCorruptionAndCancellation(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	sample := Sample{Pod: Pod{Name: "worker"}, Text: strings.Repeat("a", MaxPodBytes) + "tail"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Write(ctx, now, []Sample{sample}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := s.Write(t.Context(), now, []Sample{sample}); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(t.Context(), now.Add(time.Second), []Sample{{Pod: Pod{Name: "other"}, Failed: true}}); err != nil {
		t.Fatal(err)
	}
	records, err := s.List(t.Context(), now)
	if err != nil || len(records) != 2 || !records[0].Scans[0].Failed {
		t.Fatal(records, err)
	}
	snap := records[1].Scans[0]
	text, err := snap.Read()
	if err != nil || !snap.Truncated || len(text) != MaxPodBytes || !strings.HasSuffix(text, "tail") {
		t.Fatal(len(text), err)
	}
	if err = os.WriteFile(snap.file, []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	if kept, err := s.List(t.Context(), now); err == nil || len(kept) != 1 {
		t.Fatalf("corrupt batch hid good data: %v %v", kept, err)
	}
	if kept, err := s.batches(now, 1); err != nil || len(kept) != 0 {
		t.Fatal(kept, err)
	}
}
