package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	refreshTimeout = 2500 * time.Millisecond
	lifetime       = 4 * time.Hour
	maxSize        = 16 << 20
)

type source struct {
	piDir, cacheDir string
	offline         bool
	client          *http.Client
}

type entry struct {
	Models  []json.RawMessage `json:"models"`
	Checked int64             `json:"checkedAt"`
}

func defaultSource() source {
	s := source{piDir: os.Getenv("PI_CODING_AGENT_DIR")}
	if s.piDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			s.piDir = filepath.Join(home, ".pi", "agent")
		}
	}
	if base, err := os.UserCacheDir(); err == nil {
		s.cacheDir = filepath.Join(base, "devflow", "pi-catalog")
	}
	for _, name := range []string{"PI_OFFLINE", "PIG_OFFLINE"} {
		switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
		case "true", "1", "yes":
			s.offline = true
		}
	}
	s.client = &http.Client{Timeout: refreshTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return s
}

func read(dir, name string, dest any) {
	if !filepath.IsAbs(dir) {
		return
	}
	path := filepath.Join(dir, name)
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxSize {
		return
	}
	b, err := os.ReadFile(path)
	if err == nil && json.Valid(b) {
		_ = json.Unmarshal(b, dest)
	}
}

func (s source) readPi() map[string]entry {
	var store map[string]entry
	read(s.piDir, "models-store.json", &store)
	return store
}

func (s source) records(ctx context.Context, provider string, local entry, public bool) []json.RawMessage {
	if !public {
		return local.Models
	}
	var cached entry
	read(s.cacheDir, provider+".json", &cached)
	if len(local.Models) > 0 && (len(cached.Models) == 0 || local.Checked > cached.Checked) {
		cached = local
	}
	age := time.Since(time.UnixMilli(cached.Checked))
	if ctx.Err() != nil || s.offline || (len(cached.Models) > 0 && age >= 0 && age < lifetime) {
		return cached.Models
	}
	if fresh, err := s.fetch(ctx, provider); err == nil {
		cached = entry{Models: fresh, Checked: time.Now().UnixMilli()}
		s.save(provider, cached)
	}
	return cached.Models
}

func (s source) fetch(ctx context.Context, provider string) ([]json.RawMessage, error) {
	endpoint := "https://pi.dev/api/models/providers/" + url.PathEscape(provider) + "?types=chat%2Cimage%2Cclassifier"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("catalog unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxSize+1))
	if err != nil || len(data) > maxSize {
		return nil, errors.New("invalid catalog response")
	}
	return parse(data, provider)
}

func parse(b []byte, provider string) ([]json.RawMessage, error) {
	var rows []json.RawMessage
	b = bytes.TrimSpace(b)
	if bytes.HasPrefix(b, []byte("{")) {
		var values map[string]json.RawMessage
		if err := json.Unmarshal(b, &values); err != nil {
			return nil, err
		}
		if arr, ok := values["models"]; ok {
			if err := json.Unmarshal(arr, &rows); err != nil {
				return nil, err
			}
		} else {
			for _, raw := range values {
				rows = append(rows, raw)
			}
		}
	} else if err := json.Unmarshal(b, &rows); err != nil {
		return nil, err
	}
	// Do not replace a usable cache with an error object or unrelated catalog.
	for _, row := range rows {
		if decode(row, provider) != nil {
			return rows, nil
		}
	}
	return nil, errors.New("empty chat catalog")
}

// Only DevFlow's own cache is writable. A failed write leaves the runtime usable.
func (s source) save(provider string, v entry) {
	if !filepath.IsAbs(s.cacheDir) || os.MkdirAll(s.cacheDir, 0700) != nil {
		return
	}
	f, err := os.CreateTemp(s.cacheDir, ".pi-*")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if f.Close() == nil && err == nil {
		_ = os.Rename(f.Name(), filepath.Join(s.cacheDir, provider+".json"))
	}
}
