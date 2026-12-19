package devflow

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"devflow/internal/project"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func validKnowledgeOrigin(url string) bool {
	return slices.Contains([]string{
		"git@github.com:CGOSU/knowledge.git",
		"https://github.com/CGOSU/knowledge.git",
		"https://github.com/CGOSU/knowledge",
	}, url)
}

func knowledgeRoot() string {
	root := os.Getenv("DEVFLOW_KNOWLEDGE_DIR")
	if !filepath.IsAbs(root) {
		return ""
	}
	data, err := project.Read(root, ".git/config", 128<<10)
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

func knowledgeStatus() string {
	if knowledgeRoot() == "" {
		return "未核实本地来源"
	}
	return "本地查询"
}

func memorySearch(cwd, scope, query string) (string, error) {
	term := strings.ToLower(strings.TrimSpace(query))
	if term == "" || len(term) > 160 {
		return "", errors.New("需要 1 至 160 字节的关键词")
	}
	root := cwd
	var files []string
	switch scope {
	case "memory":
		files = project.MemoryFiles(root)
	case "knowledge":
		root = knowledgeRoot()
		if root == "" {
			return "", errors.New("未核实知识库来源，请检查 DEVFLOW_KNOWLEDGE_DIR 和 origin")
		}
		count := 0
		err := filepath.WalkDir(filepath.Join(root, "skills"), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			count++
			if count > 2000 || len(files) >= 256 {
				return fs.SkipAll
			}
			if d.IsDir() && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			if d.Type().IsRegular() && strings.HasSuffix(d.Name(), ".md") {
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				files = append(files, rel)
			}
			return nil
		})
		if err != nil {
			return "", err
		}
	default:
		return "", errors.New("仅支持 memory 或 knowledge")
	}
	var hits []string
	for _, file := range files {
		b, err := project.Read(root, file, 1<<20)
		if err != nil {
			continue
		}
		for i, line := range strings.Split(string(b), "\n") {
			if !strings.Contains(strings.ToLower(line), term) && !(i == 0 && strings.Contains(strings.ToLower(file), term)) {
				continue
			}
			text := []rune(cleanLine(line))
			name := file
			if scope == "knowledge" {
				name = filepath.Join(root, file)
			}
			hits = append(hits, fmt.Sprintf("%s:%d  %s", name, i+1, string(text[:min(140, len(text))])))
			if len(hits) == 6 {
				return strings.Join(hits, "\n") + "\n仅显示前 6 处", nil
			}
		}
	}
	if len(hits) == 0 {
		return "未在本地检索范围内找到匹配条目", nil
	}
	return strings.Join(hits, "\n"), nil
}

func (c *controller) memoryCommand(ctx sdk.Context, scope, body string) error {
	trusted, err := ctx.IsProjectTrusted()
	if err != nil || !trusted {
		return errors.New("请先在 PiG 信任当前项目")
	}
	text, err := memorySearch(ctx.Cwd(), scope, body)
	if err != nil {
		return err
	}
	ctx.Notify(text, "info")
	return nil
}
