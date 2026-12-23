package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var version = "dev"

func expandHome(path, home string) string {
	if path == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return path
}

func usagePaths(db string) (string, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	root := os.Getenv("PIG_HOME")
	if root == "" {
		if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
			root = filepath.Join(xdg, "pig")
		} else {
			root = filepath.Join(home, ".pig")
		}
	}
	agent := cmp.Or(os.Getenv("PIG_CODING_AGENT_DIR"), os.Getenv("PI_CODING_AGENT_DIR"), filepath.Join(root, "agent"))
	sessions := cmp.Or(os.Getenv("PIG_CODING_AGENT_SESSION_DIR"), os.Getenv("PI_CODING_AGENT_SESSION_DIR"), filepath.Join(agent, "sessions"))
	db = cmp.Or(db, os.Getenv("PI_USAGE_DB"), filepath.Join(agent, "pi-usage.json"))
	return expandHome(sessions, home), expandHome(db, home), nil
}

func writeBill(path, db, svg string) error {
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("SVG 输出目标必须是普通文件")
		}
		cache, err := os.Stat(db)
		if err != nil {
			return err
		}
		if os.SameFile(cache, info) {
			return errors.New("SVG 输出目标与统计缓存相同")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".pi-usage-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(svg)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}

func run(args []string, now time.Time, out io.Writer) error {
	f, err := parseArgs(args, now)
	if err != nil {
		return err
	}
	switch {
	case f.Help:
		_, err = fmt.Fprintln(out, helpText)
		return err
	case f.Version:
		_, err = fmt.Fprintln(out, "pi-usage", version)
		return err
	}
	sessions, db, err := usagePaths(f.DB)
	if err != nil {
		return err
	}
	if f.Output != "" {
		outputPath, err := filepath.Abs(f.Output)
		if err != nil {
			return err
		}
		dbPath, err := filepath.Abs(db)
		if err != nil {
			return err
		}
		if outputPath == dbPath {
			return errors.New("SVG 输出目标与统计缓存相同")
		}
	}
	events, stats, err := loadUsage(sessions, db, f.Update, now)
	if err != nil {
		return err
	}
	s := summarize(events, f, stats.CheckedAt)
	s.selection = selectionLabel(f)
	switch {
	case f.JSON:
		return json.NewEncoder(out).Encode(s)
	case f.Output != "":
		if err = writeBill(f.Output, db, billSVG(s, now)); err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, "SVG 已生成", f.Output)
	default:
		file, _ := out.(*os.File)
		_, err = fmt.Fprintln(out, formatReport(s, terminalColumns(file), useColor(file), f.Details))
	}
	return err
}

func main() {
	if err := run(os.Args[1:], time.Now(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "pi-usage:", err)
		os.Exit(1)
	}
}
