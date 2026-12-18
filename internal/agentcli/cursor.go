package agentcli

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

// A checkpoint stores only opaque digests, local IDs and the desk revision.
type checkpoint struct {
	Rev    int64
	Items  map[string]string
	Cursor string
}

type position struct {
	Acked   checkpoint
	Pending checkpoint
	Page    *inboxPage `json:",omitempty"`
}

func (p position) latestRevision() int64 {
	rev := max(p.Acked.Rev, p.Pending.Rev)
	if p.Page != nil {
		rev = max(rev, p.Page.Snapshot.Rev)
	}
	return rev
}

func fingerprint(v any) string {
	data, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func inboxScope(project, consumer string) string {
	return fingerprint([]string{"inbox-v1", project, consumer})
}

func watchScope(project, consumer, taskID, taskKey string, run int64) string {
	return fingerprint([]any{"watch-v1", project, consumer, taskID, taskKey, run})
}

func positionPath(scope string) (string, error) {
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

func (p position) save(path string) error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return renameio.WriteFile(path, data, 0o600)
}

// Serialize read-modify-write only. No lock is held during network I/O.
func updatePosition(scope string, update func(*position) (bool, error)) error {
	path, err := positionPath(scope)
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
	var p position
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
	return p.save(path)
}
