package delivery

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gofrs/flock"
	"github.com/google/renameio/v2"
)

// A Checkpoint stores only opaque digests, local IDs and the desk revision.
type Checkpoint struct {
	Rev    int64
	Items  map[string]string
	Cursor string
}

type Position struct {
	Acked         Checkpoint
	Pending       Checkpoint
	Page          *inboxPage      `json:",omitempty"`
	ClosedTasks   map[string]bool `json:"closed_tasks,omitempty"`
	PendingClosed []string        `json:"pending_closed,omitempty"`
}

func readPositionSnapshot(scope string) Position {
	path, err := PositionPath(scope)
	if err != nil {
		return Position{}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Position{}
	}
	var p Position
	if json.Unmarshal(data, &p) != nil {
		return Position{}
	}
	return p
}

func markPendingClosedTasks(scope string, keys []string) {
	if len(keys) == 0 {
		return
	}
	_ = UpdatePosition(scope, func(p *Position) (bool, error) {
		p.PendingClosed = keys
		return true, nil
	})
}

func (p Position) latestRevision() int64 {
	rev := max(p.Acked.Rev, p.Pending.Rev)
	if p.Page != nil {
		rev = max(rev, p.Page.Snapshot.Rev)
	}
	return rev
}

func Fingerprint(v any) string {
	data, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func InboxScope(project, consumer string) string {
	return Fingerprint([]string{"inbox-v1", project, consumer})
}

func WatchScope(project, consumer, taskID, taskKey string, run int64) string {
	return Fingerprint([]any{"watch-v1", project, consumer, taskID, taskKey, run})
}

func PositionPath(scope string) (string, error) {
	dir := os.Getenv("VRN_AGENT_STATE_DIR")
	if dir == "" {
		root, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(root, "vrn-agent", "inbox")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return filepath.Join(dir, scope+".json"), nil
}

func (p Position) Save(path string) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return renameio.WriteFile(path, data, 0o600)
}

// Serialize read-modify-write only. No lock is held during network I/O.
func UpdatePosition(scope string, update func(*Position) (bool, error)) error {
	path, err := PositionPath(scope)
	if err != nil {
		return err
	}
	fl := flock.New(path+".lock", flock.SetPermissions(0o600))
	if err := fl.Lock(); err != nil {
		return err
	}
	defer func() {
		_ = fl.Unlock()
	}()
	var p Position
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if json.Unmarshal(data, &p) != nil {
			return errors.New("повреждена позиция чтения vrn-agent")
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	changed, err := update(&p)
	if err != nil || !changed {
		return err
	}
	return p.Save(path)
}
