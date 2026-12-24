package devflow

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"devflow/internal/project"
)

const (
	knowledgeEntryLimit = 256
	knowledgeScanLimit  = 2000
)

var errKnowledgeUnavailable = errors.New("未找到可用的本地知识库，请检查用户级知识库登记、DEVFLOW_KNOWLEDGE_DIR、origin 和 skills 目录")

func validKnowledgeOrigin(url string) bool {
	switch strings.TrimSuffix(url, ".git") {
	case "git@github.com:CGOSU/knowledge", "ssh://git@github.com/CGOSU/knowledge", "https://github.com/CGOSU/knowledge":
		return true
	}
	return false
}

func verifiedKnowledgeRoot(root string) string {
	if !filepath.IsAbs(root) || cleanLine(root) != root {
		return ""
	}
	root = filepath.Clean(root)
	for _, dir := range []string{root, filepath.Join(root, "skills")} {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return ""
		}
	}
	data, err := project.Read(root, filepath.Join(".git", "config"), 128<<10)
	if err != nil {
		return ""
	}
	var urls []string
	origin := false
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			origin = line == `[remote "origin"]`
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if origin && ok && strings.EqualFold(strings.TrimSpace(k), "url") {
			urls = append(urls, strings.TrimSpace(v))
		}
	}
	if len(urls) != 1 || !validKnowledgeOrigin(urls[0]) {
		return ""
	}
	return root
}

func knowledgeRoot() string {
	if dir, set := os.LookupEnv("DEVFLOW_KNOWLEDGE_DIR"); set {
		return verifiedKnowledgeRoot(dir)
	}
	for _, dir := range project.KnowledgeCandidates() {
		if root := verifiedKnowledgeRoot(dir); root != "" {
			return root
		}
	}
	return ""
}

func knowledgeStatus() string {
	if knowledgeRoot() == "" {
		return "未核实本地来源"
	}
	return "本地索引与查询"
}

type knowledgeCache struct {
	mu         sync.Mutex
	root, text string
}

func (c *controller) resetKnowledge() {
	k := &c.knowledge
	k.mu.Lock()
	k.root, k.text = "", ""
	k.mu.Unlock()
}

func (c *controller) knowledgeIndex(refresh bool) string {
	k := &c.knowledge
	k.mu.Lock()
	defer k.mu.Unlock()
	// Cache the directory listing only. A removed registration or changed
	// origin must take effect before the next prompt, even in the same session.
	root := knowledgeRoot()
	if root == "" {
		k.root, k.text = "", ""
		return ""
	}
	if refresh || k.root != root || k.text == "" {
		k.root, k.text = root, buildKnowledgeIndex(filepath.Join(root, "skills"))
	}
	return k.text
}

var knowledgeSegment = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// Match Pi's <category>/<topic>/SKILL.md convention without reading bodies
// or descending into a topic's auxiliary files.
func buildKnowledgeIndex(dir string) string {
	var entries []string
	visited := 0
	truncated := false
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		visited++
		if visited > knowledgeScanLimit {
			truncated = true
			return fs.SkipAll
		}
		if !d.IsDir() {
			return nil
		}
		if !knowledgeSegment.MatchString(d.Name()) {
			return fs.SkipDir
		}
		parent := filepath.Dir(path)
		if parent == dir {
			return nil
		}
		if info, err := os.Lstat(filepath.Join(path, "SKILL.md")); err == nil && info.Mode().IsRegular() {
			if len(entries) == knowledgeEntryLimit {
				truncated = true
				return fs.SkipAll
			}
			entries = append(entries, filepath.Base(parent)+"/"+d.Name()+"/SKILL.md")
		}
		return fs.SkipDir
	})
	if err != nil {
		return ""
	}
	count := fmt.Sprintf("共 %d 项", len(entries))
	if truncated {
		count = fmt.Sprintf("已达扫描上限，仅列出 %d 项", len(entries))
	}
	return fmt.Sprintf("CGOSU 知识库%s。路径相对于 %s，主题导航见 README.md。\n仅在任务相关时用 read 读取对应条目。优先遵循项目约定，读写规则见用户级 skill-config 的 references/global.md。不要编辑 Pi 包缓存。索引不授予执行、写入或推送权限。", count, dir) + "\n" + strings.Join(entries, "\n")
}
