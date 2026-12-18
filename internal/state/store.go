// Package state stores workflow checkpoints and local review baselines. Child transcripts belong to PiG.
package state

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"devflow/internal/queue"
	"devflow/internal/roles"
)

// SoLSavings holds cumulative reductions, not billed token usage.
type SoLSavings struct {
	Packed, Reduced, Compacted int
	Recalls, Fusions           int
	// Packed includes both historical packages and first-response previews.
	PreviewCount, NestedCount     int
	OriginalTokens, PreviewTokens int
}

func (s SoLSavings) Total() int {
	return s.Packed + s.Reduced + s.Compacted
}

type Proof struct{ Index, Digest string }

type Record struct {
	ProjectContext                   map[roles.Role]string `json:",omitempty"`
	Verified                         map[string]Proof      `json:",omitempty"`
	Brief                            string                `json:",omitempty"`
	Savings                          SoLSavings            `json:"Savings,omitzero"`
	ID, Project, Parent, Leaf, Scope string
	Revision                         int
	Snapshot                         roles.Snapshot
	Plan                             queue.Plan
	Closed                           bool
}

type Store struct {
	Dir string
}

func Open(cwd string) (Store, error) {
	s, err := location(cwd)
	if err != nil {
		return Store{}, err
	}
	return s, os.MkdirAll(s.Dir, 0700)
}

// RecentWorkflow is a read-only projection, never a second persisted record.
type RecentWorkflow struct {
	ID, Title        string
	Phase            queue.Phase
	Completed, Total int
	Updated          time.Time
}

func (r RecentWorkflow) String() string {
	return fmt.Sprintf("%s  %s  %d/%d  %s", r.ID, r.Phase, r.Completed, r.Total, r.Updated.Format("01-02 15:04"))
}

// RecentFor does not create state directories when browsing the control panel.
func RecentFor(cwd string) ([]RecentWorkflow, error) {
	s, err := location(cwd)
	if err != nil {
		return nil, err
	}
	rows, err := s.Recent()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return rows, err
}

func location(cwd string) (Store, error) {
	base := os.Getenv("DEVFLOW_STATE_DIR")
	if base == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return Store{}, err
		}
		base = filepath.Join(dir, "devflow", "state")
	}
	if !filepath.IsAbs(base) {
		return Store{}, errors.New("DEVFLOW_STATE_DIR 需要绝对路径")
	}
	dir := filepath.Join(base, fmt.Sprintf("%x", sha256.Sum256([]byte(cwd)))[:24])
	return Store{dir}, nil
}

func ID() string { return rand.Text() }

var idPattern = regexp.MustCompile("^[A-Z2-7]{26}$")

func (s Store) Load(id string) (Record, error) {
	var r Record
	if !idPattern.MatchString(id) {
		return r, errors.New("无效工作流编号")
	}
	b, err := os.ReadFile(filepath.Join(s.Dir, id+".json"))
	if err != nil {
		return r, err
	}
	if err = json.Unmarshal(b, &r); err != nil {
		return r, err
	}
	if r.ID != id || r.Revision < 1 || r.Plan.Index < 0 || r.Plan.Index > len(r.Plan.Tasks) {
		return Record{}, errors.New("工作流记录无效")
	}
	return r, nil
}

// The caller writes Running durably before handing control to a model. Revisions
// prevent a second process from continuing an already claimed checkpoint.
func (s Store) Save(r *Record) error {
	if !idPattern.MatchString(r.ID) {
		return errors.New("无效工作流编号")
	}
	dir, err := os.Open(s.Dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(dir.Fd()), syscall.LOCK_UN)
	old, err := s.Load(r.ID)
	if err != nil && (!errors.Is(err, os.ErrNotExist) || r.Revision != 0) {
		return err
	}
	if old.Revision != r.Revision || old.Closed {
		return errors.New("检查点已更新或关闭，拒绝旧实例重复派发")
	}
	next := *r
	next.Revision++
	f, err := os.CreateTemp(s.Dir, ".checkpoint-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(next); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), filepath.Join(s.Dir, r.ID+".json")); err != nil {
		return err
	}
	r.Revision = next.Revision
	return dir.Sync()
}

// Claim holds an advisory lock for the lifetime of a live workflow. A process
// crash releases it without implying anything about the last dispatched task.
func (s Store) Claim(id string) (func(), error) {
	if !idPattern.MatchString(id) {
		return nil, errors.New("无效工作流编号")
	}
	file, err := os.OpenFile(filepath.Join(s.Dir, id+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, errors.New("工作流仍被其他运行实例占用")
	}
	return func() { file.Close() }, nil
}

// Recent lists current-project checkpoints without opening model transcripts.
func (s Store) Recent() ([]RecentWorkflow, error) {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return nil, err
	}
	type item struct {
		stamp int64
		name  string
	}
	var files []item
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !idPattern.MatchString(id) || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err == nil {
			files = append(files, item{info.ModTime().UnixNano(), id})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].stamp > files[j].stamp })
	var rows []RecentWorkflow
	for _, file := range files {
		r, err := s.Load(file.name)
		if err != nil || r.Closed {
			continue
		}
		phase := r.Plan.Phase
		if phase == queue.Running {
			phase = queue.Unknown
		}
		title := r.Plan.Goal
		if title == "" && len(r.Plan.Tasks) > 0 {
			title = r.Plan.Tasks[min(r.Plan.Index, len(r.Plan.Tasks)-1)].Task
		}
		rows = append(rows, RecentWorkflow{ID: file.name, Title: title, Phase: phase, Completed: r.Plan.Index, Total: len(r.Plan.Tasks), Updated: time.Unix(0, file.stamp).Local()})
		if len(rows) == 12 {
			break
		}
	}
	return rows, nil
}
