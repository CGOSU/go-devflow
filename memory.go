package devflow

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"devflow/internal/project"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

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
			return "", errKnowledgeUnavailable
		}
		count := 0
		err := filepath.WalkDir(filepath.Join(root, "skills"), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			count++
			if count > knowledgeScanLimit || len(files) >= knowledgeEntryLimit {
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
				name = cleanLine(filepath.Join(root, file))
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
	if scope == "knowledge" && strings.TrimSpace(body) == "" {
		index := c.knowledgeIndex(true)
		if index == "" {
			return errKnowledgeUnavailable
		}
		ctx.Notify(index, "info")
		return nil
	}
	text, err := memorySearch(ctx.Cwd(), scope, body)
	if err != nil {
		return err
	}
	ctx.Notify(text, "info")
	return nil
}
