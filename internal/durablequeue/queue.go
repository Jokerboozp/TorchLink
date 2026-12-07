package durablequeue

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iot-platform/internal/model"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var ErrQuarantined = errors.New("raw is quarantined; operator review is required")

var ErrQueueFull = errors.New("durable queue is full; data was not acknowledged")

type Queue struct {
	mu             sync.Mutex
	root           string
	maxBytes, used int64
	// items counts active, rejected and corrupt entries, which all use capacity.
	maxItems, items int
	lock            *os.File
	closed          bool
	// order is the first-reception order of active entries; Next serves its
	// head so a backlog drains first in, first out. Entries leave active
	// when acknowledged, rejected, quarantined or discarded and are skipped
	// lazily. The directory lock makes this process the only writer.
	order             []string
	active            map[string]bool
	rejected, corrupt int
}

func OpenQueue(root string, maxBytes int64, maxItems int) (*Queue, error) {
	if maxBytes < 1 || maxItems < 1 {
		return nil, errors.New("invalid queue limits")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	lock, err := lockQueue(filepath.Join(root, ".lock"))
	if err != nil {
		return nil, err
	}
	q := &Queue{root: root, maxBytes: maxBytes, maxItems: maxItems, lock: lock, active: map[string]bool{}}
	entries, err := os.ReadDir(root)
	if err != nil {
		q.Close()
		return nil, err
	}
	// Each entry is written once (identical retransmissions keep the file),
	// so its modification time is its first reception.
	written := map[string]time.Time{}
	for _, entry := range entries {
		if !queueEntry(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			q.Close()
			return nil, errors.New("invalid queue entry")
		}
		q.used += info.Size()
		q.items++
		switch {
		case strings.HasSuffix(entry.Name(), ".json"):
			q.order = append(q.order, entry.Name())
			q.active[entry.Name()] = true
			written[entry.Name()] = info.ModTime()
		case strings.HasSuffix(entry.Name(), ".rejected"):
			q.rejected++
		case strings.HasSuffix(entry.Name(), ".corrupt"):
			q.corrupt++
		}
	}
	sort.SliceStable(q.order, func(i, j int) bool {
		a, b := written[q.order[i]], written[q.order[j]]
		if !a.Equal(b) {
			return a.Before(b)
		}
		return q.order[i] < q.order[j]
	})
	return q, nil
}

func (q *Queue) enqueue(name string) {
	if !q.active[name] {
		q.active[name] = true
		q.order = append(q.order, name)
	}
}

// head returns the oldest active entry, dropping settled names on the way.
func (q *Queue) head() (string, bool) {
	for len(q.order) > 0 {
		if name := q.order[0]; q.active[name] {
			return name, true
		}
		q.order[0] = ""
		q.order = q.order[1:]
	}
	q.order = nil
	return "", false
}
func (q *Queue) Close() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return nil
	}
	q.closed = true
	return q.lock.Close()
}
func queueName(raw model.RawMessage) string {
	h := sha256.Sum256([]byte(raw.TenantID + "\x00" + raw.MessageID))
	return hex.EncodeToString(h[:]) + ".json"
}
func (q *Queue) Put(raw model.RawMessage) error { return q.put(raw, false) }

// PutReceived stamps the first transport reception and preserves it on an
// identical retransmission. All other fields must still match byte-for-byte.
func (q *Queue) PutReceived(raw model.RawMessage) error { return q.put(raw, true) }
func (q *Queue) put(raw model.RawMessage, stamp bool) error {
	if raw.TenantID == "" || raw.MessageID == "" {
		return errors.New("raw identity is required")
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	target := filepath.Join(q.root, queueName(raw))
	if q.closed {
		return os.ErrClosed
	}
	if stamp {
		if old, err := os.ReadFile(target); err == nil {
			var saved model.RawMessage
			if json.Unmarshal(old, &saved) != nil {
				return ErrQuarantined
			}
			raw.ReceivedAt = saved.ReceivedAt
		} else if os.IsNotExist(err) {
			raw.ReceivedAt = time.Now().UnixMilli()
		} else {
			return err
		}
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	if len(b) > 1<<20 {
		return errors.New("raw exceeds 1 MiB")
	}
	for _, suffix := range []string{".rejected", ".corrupt"} {
		if _, err := os.Lstat(target + suffix); err == nil {
			return ErrQuarantined
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	if old, err := os.ReadFile(target); err == nil {
		if !bytes.Equal(old, b) {
			return model.ErrRawConflict
		}
		// A prior write may have renamed successfully but failed its directory
		// flush. Retrying the receipt must complete that flush before success.
		return syncDirectory(q.root)
	} else if !os.IsNotExist(err) {
		return err
	}
	if q.items >= q.maxItems || q.used+int64(len(b)) > q.maxBytes {
		return ErrQueueFull
	}
	if err := atomicFile(target, b); err != nil {
		// Keep capacity accounting correct after a post-rename flush failure.
		if info, statErr := os.Stat(target); statErr == nil {
			q.used += info.Size()
			q.items++
			q.enqueue(filepath.Base(target))
		}
		return err
	}
	q.used += int64(len(b))
	q.items++
	q.enqueue(filepath.Base(target))
	return nil
}

// Next returns the oldest unsettled entry, in first-reception order.
func (q *Queue) Next() (model.RawMessage, bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var raw model.RawMessage
	if q.closed {
		return raw, false, os.ErrClosed
	}
	var name, path string
	var info os.FileInfo
	for {
		var found bool
		if name, found = q.head(); !found {
			return raw, false, nil
		}
		path = filepath.Join(q.root, name)
		var err error
		if info, err = os.Lstat(path); err == nil {
			break
		} else if !os.IsNotExist(err) {
			return raw, false, err
		}
		// Removed outside the queue; nothing remains to deliver.
		delete(q.active, name)
	}
	if !info.Mode().IsRegular() {
		return raw, false, errors.New("queue entry is not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return raw, false, err
	}
	b, readErr := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	closeErr := f.Close()
	if readErr != nil {
		return raw, false, readErr
	}
	if closeErr != nil {
		return raw, false, closeErr
	}
	reason := ""
	if len(b) > 1<<20 {
		reason = "entry exceeds 1 MiB"
	} else if json.Unmarshal(b, &raw) != nil {
		reason = "invalid JSON"
	} else if raw.TenantID == "" || raw.MessageID == "" || queueName(raw) != name {
		reason = "identity checksum mismatch"
	}
	if reason != "" {
		// Retain the exact bytes in a separate quarantine. Operator retry of
		// server rejections must never requeue unreadable or mismatched data.
		if _, err := os.Lstat(path + ".corrupt"); err == nil {
			return raw, false, errors.New("corrupt quarantine already exists")
		} else if !os.IsNotExist(err) {
			return raw, false, err
		}
		if err := os.Rename(path, path+".corrupt"); err != nil {
			return raw, false, err
		}
		delete(q.active, name)
		q.corrupt++
		if err := syncDirectory(q.root); err != nil {
			return raw, false, err
		}
		return model.RawMessage{}, false, fmt.Errorf("queue entry %s quarantined: %s", name, reason)
	}
	return raw, true, nil
}
func (q *Queue) Ack(raw model.RawMessage) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return os.ErrClosed
	}
	path := filepath.Join(q.root, queueName(raw))
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = os.Remove(path); err != nil {
		return err
	}
	delete(q.active, filepath.Base(path))
	q.used -= info.Size()
	q.items--
	return syncDirectory(q.root)
}

// DiscardMatching is an explicit runtime cleanup operation. It holds the queue
// lock while checking stored identities and updates the same capacity counters
// used by Put; callers must also serialize their in-flight handler with cleanup.
// Unreadable, oversized, nonregular and identity-mismatched entries are retained.
// The match function must select only independently authorized fixture identities.
func (q *Queue) DiscardMatching(ctx context.Context, match func(model.RawMessage) bool) (removed, skipped int64, err error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return 0, 0, os.ErrClosed
	}
	if match == nil {
		return 0, 0, errors.New("discard identity predicate is required")
	}
	entries, err := os.ReadDir(q.root)
	if err != nil {
		return 0, 0, err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return removed, skipped, err
		}
		if !queueEntry(entry.Name()) {
			continue
		}
		path := filepath.Join(q.root, entry.Name())
		info, err := os.Lstat(path)
		if err != nil {
			return removed, skipped, err
		}
		if !info.Mode().IsRegular() || info.Size() > 1<<20 {
			skipped++
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return removed, skipped, err
		}
		var raw model.RawMessage
		name := strings.TrimSuffix(strings.TrimSuffix(entry.Name(), ".rejected"), ".corrupt")
		if json.Unmarshal(data, &raw) != nil || raw.TenantID == "" || raw.MessageID == "" || queueName(raw) != name || !match(raw) {
			skipped++
			continue
		}
		if err := os.Remove(path); err != nil {
			return removed, skipped, err
		}
		delete(q.active, entry.Name())
		switch {
		case strings.HasSuffix(entry.Name(), ".rejected"):
			q.rejected--
		case strings.HasSuffix(entry.Name(), ".corrupt"):
			q.corrupt--
		}
		q.used -= info.Size()
		q.items--
		removed++
		// Persist each removal before returning, including on a later partial
		// failure. Retry observes only remaining entries and cannot double count.
		if err := syncDirectory(q.root); err != nil {
			return removed, skipped, err
		}
	}
	return removed, skipped, nil
}
func (q *Queue) Depth() int { q.mu.Lock(); defer q.mu.Unlock(); return len(q.active) }
func atomicFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

// Reject retains permanent failures on disk while allowing later messages to upload.
func (q *Queue) Reject(raw model.RawMessage) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return os.ErrClosed
	}
	path := filepath.Join(q.root, queueName(raw))
	if err := os.Rename(path, path+".rejected"); err != nil {
		return err
	}
	delete(q.active, filepath.Base(path))
	q.rejected++
	return syncDirectory(q.root)
}
func (q *Queue) Rejected() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.rejected
}

// RetryRejected is an explicit operator action after correcting assignments or data.
func (q *Queue) RetryRejected() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return os.ErrClosed
	}
	entries, err := os.ReadDir(q.root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json.rejected") {
			source := filepath.Join(q.root, entry.Name())
			target := strings.TrimSuffix(source, ".rejected")
			if _, err := os.Stat(target); err == nil {
				return errors.New("active queue already contains rejected id")
			}
			if err := os.Rename(source, target); err != nil {
				return err
			}
			q.rejected--
			q.enqueue(filepath.Base(target))
		}
	}
	return syncDirectory(q.root)
}

func queueEntry(name string) bool {
	return strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".rejected") || strings.HasSuffix(name, ".corrupt")
}
func (q *Queue) Corrupt() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.corrupt
}
