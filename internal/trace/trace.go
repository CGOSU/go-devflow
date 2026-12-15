// Package trace records structured facts only. There is intentionally no
// arbitrary payload, prompt, error string or tool argument on Event.
package trace

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const maxSize = 2 << 20

type Event struct {
	Requests     int    `json:"requests,omitempty"`
	ToolCalls    int    `json:"toolCalls,omitempty"`
	HeapBytes    uint64 `json:"heapBytes,omitempty"`
	BeforeBytes  int    `json:"beforeBytes,omitempty"`
	AfterBytes   int    `json:"afterBytes,omitempty"`
	Forecast     int    `json:"forecastRequests,omitempty"`
	SavedTokens  int    `json:"estimatedSavedTokens,omitempty"`
	FirstDeltaMS *int64 `json:"firstDeltaMs,omitempty"`
	Tokens       *int   `json:"contextTokens,omitempty"`
	Window       int    `json:"contextWindow,omitempty"`
	Profile      string `json:"profile,omitempty"`
	Step         int    `json:"step,omitempty"`
	Attempt      int    `json:"attempt,omitempty"`
	SharedBytes  int    `json:"sharedBytes,omitempty"`
	FirstTextMS  *int64 `json:"firstTextMs,omitempty"`

	Model     string `json:"model,omitempty"`
	Thinking  string `json:"thinking,omitempty"`
	FileKey   string `json:"fileKey,omitempty"`
	Offset    *int64 `json:"requestedOffset,omitempty"`
	Limit     *int64 `json:"requestedLimit,omitempty"`
	TextBytes *int64 `json:"textBytes,omitempty"`
	TextKey   string `json:"textKey,omitempty"`

	Event            string `json:"event"`
	Role             string `json:"role,omitempty"`
	SessionKey       string `json:"sessionKey,omitempty"`
	TaskID           string `json:"taskId,omitempty"`
	HandoffID        string `json:"handoffId,omitempty"`
	RequestID        string `json:"requestId,omitempty"`
	ToolCallID       string `json:"toolCallId,omitempty"`
	ParentToolCallID string `json:"parentToolCallId,omitempty"`
	ToolName         string `json:"toolName,omitempty"`
	Status           string `json:"status,omitempty"`
	ElapsedMS        *int64 `json:"elapsedMs,omitempty"`
	Reused           *bool  `json:"sessionReused,omitempty"`
	From             *int   `json:"fromCursor,omitempty"`
	To               *int   `json:"toCursor,omitempty"`
	Usage            *Usage `json:"usage,omitempty"`
}

type Usage struct {
	Input      *int64 `json:"input"`
	Output     *int64 `json:"output"`
	CacheRead  *int64 `json:"cacheRead"`
	CacheWrite *int64 `json:"cacheWrite"`
}

type record struct {
	V        int       `json:"v"`
	TS       time.Time `json:"ts"`
	Runtime  string    `json:"runtimeId"`
	Workflow string    `json:"workflowId"`
	Seq      uint64    `json:"seq"`
	Event
}

type Log struct {
	mu                      sync.Mutex
	file, runtime, workflow string
	seq                     uint64
	failed                  bool
	secret                  []byte
}

func New(dir, runtime string) *Log {
	return ForWorkflow(dir, runtime, rand.Text())
}

func ForWorkflow(dir, runtime, id string) *Log {
	log := &Log{runtime: runtime, workflow: id}
	if dir != "" {
		log.secret = []byte(rand.Text())
		log.file = filepath.Join(dir, id+"-"+runtime+".jsonl")
	}
	return log
}

// Keys let readers match identical observations inside a workflow. The salt
// never goes to disk. No file is opened a second time for diagnostics.
func (l *Log) fingerprint(value string) string {
	mac := hmac.New(sha256.New, l.secret)
	mac.Write([]byte(value))
	return hex.EncodeToString(mac.Sum(nil)[:12])
}

func (l *Log) ReadInput(e *Event, args map[string]any) {
	if len(l.secret) == 0 {
		return
	}
	if path, ok := args["path"].(string); ok && path != "" {
		e.FileKey = l.fingerprint(path)
	}
}

func (l *Log) ReadResult(e *Event, content []any) {
	if len(l.secret) == 0 || len(content) != 1 {
		return
	}
	part, _ := content[0].(map[string]any)
	if text, ok := part["text"].(string); ok && part["type"] == "text" {
		size := int64(len(text))
		e.TextBytes = &size
		e.TextKey = l.fingerprint(text)
	}
}

func (l *Log) Enabled() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.file != "" && !l.failed
}

func (l *Log) Status() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed {
		return "写入失败，已停录"
	}
	if l.file == "" {
		return "关闭"
	}
	return l.file
}

func (l *Log) Write(e Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == "" || l.failed {
		return
	}
	l.seq++
	line, err := json.Marshal(record{1, time.Now().UTC(), l.runtime, l.workflow, l.seq, e})
	if err != nil || l.append(append(line, '\n')) != nil {
		l.failed = true
	}
}

func (l *Log) append(line []byte) error {
	if l.seq == 1 {
		if err := os.MkdirAll(filepath.Dir(l.file), 0700); err != nil {
			return err
		}
	}
	flags := os.O_WRONLY | os.O_APPEND
	if l.seq == 1 {
		flags |= os.O_CREATE | os.O_EXCL
	} else {
		info, err := os.Lstat(l.file)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return os.ErrInvalid
		}
		if info.Size()+int64(len(line)) > maxSize {
			if err := os.Rename(l.file, l.file+".1"); err != nil {
				return err
			}
			flags |= os.O_CREATE | os.O_EXCL
		}
	}
	f, err := os.OpenFile(l.file, flags, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(line)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}
