// Package history stores optional, local snapshots of the picker's monitor reads.
// Each scan is immutable. Listing pods only reads the ZIP directories, and
// opening a snapshot decompresses just the selected pod.
package history

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	MaxPodBytes    = 4 << 20
	MaxScanBytes   = 32 << 20
	maxStoredBytes = 256 << 20
)

type Store struct{ dir string }

func Open(kubeContext, namespace string) (Store, error) {
	if kubeContext == "" || namespace == "" {
		return Store{}, errors.New("history needs a context and namespace")
	}
	root, err := os.UserCacheDir()
	if err != nil {
		return Store{}, err
	}
	key := sha256.Sum256([]byte(kubeContext + "\x00" + namespace))
	return Store{filepath.Join(root, "tailg", "pod-history", fmt.Sprintf("%x", key))}, nil
}

type Pod struct {
	Name, UID, App, Phase, ImageTags string
	Started                          time.Time
}
type Sample struct {
	Pod
	Lines, Errors, Warnings int
	Failed, Truncated       bool
	Text                    string `json:"-"`
}
type Snapshot struct {
	Sample
	At    time.Time
	file  string
	entry int
}
type Record struct {
	Pod
	Scans []Snapshot // newest first
}

func (s Store) Retention() (time.Duration, error) {
	if s.dir == "" {
		return 0, nil
	}
	data, err := os.ReadFile(filepath.Join(s.dir, "retention"))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	d, err := time.ParseDuration(string(data))
	if err != nil || !valid(d) {
		return 0, errors.New("invalid pod history retention")
	}
	return d, nil
}

func valid(d time.Duration) bool {
	return d == 0 || d == 24*time.Hour || d == 7*24*time.Hour || d == 30*24*time.Hour
}

// Configure is only called for an explicit user choice. Zero turns capture
// off and erases this scope's snapshots after confirmation in the picker.
func (s Store) Configure(d time.Duration) error {
	if !valid(d) || s.dir == "" {
		return errors.New("invalid history configuration")
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.dir, "setting-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(d.String())
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(s.dir, "retention"))
}

// Write publishes only complete scans, even with several pickers open.
func (s Store) Write(ctx context.Context, at time.Time, samples []Sample) error {
	d, err := s.Retention()
	if err != nil || d == 0 || len(samples) == 0 {
		return err
	}
	f, err := os.CreateTemp(s.dir, "scan-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	w := zip.NewWriter(f)
	remaining := MaxScanBytes
	for i, sample := range samples {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := min(len(sample.Text), MaxPodBytes, remaining)
		if n < len(sample.Text) {
			sample.Truncated = true
		}
		remaining -= n
		meta, err := json.Marshal(sample)
		if err != nil {
			return err
		}
		entry, err := w.CreateHeader(&zip.FileHeader{Name: strconv.Itoa(i), Comment: string(meta), Method: zip.Deflate})
		if err != nil {
			return err
		}
		if _, err = io.WriteString(entry, sample.Text[len(sample.Text)-n:]); err != nil {
			return err
		}
	}
	if err = w.Close(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	name := fmt.Sprintf("%019d-%s.zip", at.UnixNano(), filepath.Base(f.Name()))
	if err = os.Rename(f.Name(), filepath.Join(s.dir, name)); err != nil {
		return err
	}
	return s.Prune(time.Now())
}

type batch struct {
	file string
	at   time.Time
}

func (s Store) Prune(now time.Time) error {
	_, err := s.batches(now, maxStoredBytes)
	return err
}

// ReadDir is sorted by filename. Prefer recent scans when the byte limit
// forces eviction before the requested age.
func (s Store) batches(now time.Time, limit int64) ([]batch, error) {
	d, err := s.Retention()
	if err != nil || s.dir == "" {
		return nil, err
	}
	files, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var result []batch
	var firstErr error
	for i := len(files) - 1; i >= 0; i-- {
		f := files[i]
		name := f.Name()
		if f.Type().IsRegular() && strings.HasPrefix(name, "scan-") {
			// A killed process may have left an unpublished temporary archive.
			if info, err := f.Info(); err == nil && now.Sub(info.ModTime()) > time.Hour {
				if err := os.Remove(filepath.Join(s.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
					firstErr = err
				}
			}
		}
		if !f.Type().IsRegular() || !strings.HasSuffix(name, ".zip") {
			continue
		}
		prefix, rest, _ := strings.Cut(name, "-scan-")
		ns, err := strconv.ParseInt(prefix, 10, 64)
		if err != nil || rest == "" {
			continue
		}
		path := filepath.Join(s.dir, name)
		at := time.Unix(0, ns)
		info, err := f.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		limit -= info.Size()
		if d == 0 || !at.After(now.Add(-d)) || limit < 0 {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
				firstErr = err
			}
			continue
		}
		result = append(result, batch{path, at})
	}
	return result, firstErr
}

func (s Store) List(ctx context.Context, now time.Time) ([]Record, error) {
	scans, warning := s.batches(now, maxStoredBytes)
	type identity struct{ name, uid string }
	byPod := map[identity]int{}
	var records []Record
	for _, scan := range scans {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r, err := zip.OpenReader(scan.file)
		if err != nil {
			warning = err
			continue
		}
		for i, f := range r.File {
			var sample Sample
			if json.Unmarshal([]byte(f.Comment), &sample) != nil || sample.Name == "" {
				warning = errors.New("invalid pod history entry")
				continue
			}
			id := identity{sample.Name, sample.UID}
			if id.uid == "" {
				id.uid = sample.Started.String()
			}
			index, ok := byPod[id]
			if !ok {
				index = len(records)
				byPod[id] = index
				records = append(records, Record{Pod: sample.Pod})
			}
			record := &records[index]
			record.Scans = append(record.Scans, Snapshot{sample, scan.at, scan.file, i})
		}
		r.Close()
	}
	sort.SliceStable(records, func(i, j int) bool {
		a, b := records[i], records[j]
		if a.Scans[0].At.Equal(b.Scans[0].At) {
			return a.Name < b.Name
		}
		return a.Scans[0].At.After(b.Scans[0].At)
	})
	return records, warning
}

func (snap Snapshot) Read() (string, error) {
	r, err := zip.OpenReader(snap.file)
	if err != nil {
		return "", err
	}
	defer r.Close()
	if snap.entry < 0 || snap.entry >= len(r.File) {
		return "", errors.New("missing history entry")
	}
	reader, err := r.File[snap.entry].Open()
	if err != nil {
		return "", err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, MaxPodBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > MaxPodBytes {
		return "", errors.New("oversize history entry")
	}
	return string(data), nil
}
