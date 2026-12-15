package roles

import (
	"errors"

	"devflow/internal/trace"
)

// Snapshot excludes session transcripts. PiG persists those under its own format.
type Snapshot struct {
	Handoff Handoff `json:",omitzero"`
	Shared  []string
	Tasks   int
	Slots   map[Role]Reference
}

type Reference struct {
	Key            string
	Cursor         int
	File, ID, Leaf string
	Model          string `json:",omitempty"`
}

func (w *Workflow) Snapshot() Snapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := Snapshot{Handoff: w.handoff, Shared: append([]string(nil), w.shared...), Tasks: w.tasks, Slots: map[Role]Reference{}}
	for r, v := range w.sessions {
		s.Slots[r] = Reference{Key: v.key, Cursor: v.cursor}
	}
	return s
}

func Restore(log *trace.Log, s Snapshot) (*Workflow, error) {
	w := New(log)
	w.tasks = s.Tasks
	w.handoff = s.Handoff
	for _, text := range s.Shared {
		w.sharedBytes += len(text)
		w.shared = append(w.shared, text)
	}
	if w.sharedBytes > MaxSharedBytes || s.Tasks < 0 {
		return nil, errors.New("无效共享游标")
	}
	for r, ref := range s.Slots {
		if r.Instruction() == "" || ref.Cursor < 0 || ref.Cursor > len(w.shared) || ref.Key == "" {
			return nil, errors.New("无效角色检查点")
		}
		w.sessions[r] = &slot{key: ref.Key, cursor: ref.Cursor}
	}
	return w, nil
}

func (w *Workflow) Cancel() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.active == nil {
		return false
	}
	w.active()
	return true
}

// A user-confirmed retry starts a clean child, never a transcript with unpaired tool calls.
func (w *Workflow) Forget(r Role) {
	w.mu.Lock()
	s := w.sessions[r]
	delete(w.sessions, r)
	w.unknown = false
	w.mu.Unlock()
	if s != nil && s.session != nil {
		s.session.Dispose()
	}
}
