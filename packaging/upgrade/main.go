// Command upgrade builds and checks a candidate before replacing pig and pi-usage.
package main

import (
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	pigModule = "github.com/Pi-in-Go/PiG"
	sdkModule = pigModule + "/extensions/sdk"
	releases  = "https://api.github.com/repos/Pi-in-Go/PiG/releases/latest"
)

var stable = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func main() {
	check := flag.Bool("check", false, "只检查版本，不构建或安装")
	version := flag.String("version", "", "指定正式版本并重新构建，例如 v0.9.5")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := upgrade(*version, *check); err != nil {
		fmt.Fprintln(os.Stderr, "DevFlow 升级失败：", err)
		os.Exit(1)
	}
}

func latest(url string) (string, error) {
	client := http.Client{Timeout: 20 * time.Second}
	response, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("查询 PiG 官方最新版本返回 %s", response.Status)
	}
	var release struct {
		Tag               string `json:"tag_name"`
		Draft, Prerelease bool
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&release); err != nil {
		return "", err
	}
	if release.Draft || release.Prerelease || !stable.MatchString(release.Tag) {
		return "", fmt.Errorf("PiG 发布标签 %q 不是正式版本", release.Tag)
	}
	return release.Tag, nil
}

// Compare canonical vMAJOR.MINOR.PATCH tags without relying on sort -V.
func older(a, b string) bool {
	left, right := strings.Split(a[1:], "."), strings.Split(b[1:], ".")
	for i, x := range left {
		y := right[i]
		if len(x) != len(y) {
			return len(x) < len(y)
		}
		if x != y {
			return x < y
		}
	}
	return false
}

func command(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir, cmd.Stderr = dir, os.Stderr
	return cmd
}

func output(dir string, args ...string) (string, error) {
	b, err := command(dir, args...).Output()
	return strings.TrimSpace(string(b)), err
}

func run(dir string, args ...string) error {
	cmd := command(dir, args...)
	cmd.Stdout = os.Stdout
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", strings.Join(args, " "), err)
	}
	return nil
}

func moduleVersion(dir, module string) (string, error) {
	v, err := output(dir, "go", "list", "-mod=readonly", "-m", "-f", "{{if not .Replace}}{{.Version}}{{end}}", module)
	if err != nil || v == "" {
		return "", fmt.Errorf("无法确定 %s 的版本，请检查 go.mod 及 replace 设置", module)
	}
	return v, nil
}

func binaryVersion(path string) (string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("拒绝覆盖符号链接或特殊文件 %s", path)
	}
	out, err := output(filepath.Dir(path), path, "version")
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(out, "\n")
	v := "v" + strings.TrimPrefix(line, "pig: ")
	if !strings.HasPrefix(line, "pig: ") || !stable.MatchString(v) {
		return "", fmt.Errorf("无法识别 %s 的 PiG 版本", path)
	}
	return v, nil
}

// Piglet embeds the temporary module path in Go build metadata. Equivalent
// rebuilds can have different hashes, and a user may have removed dist/.
func fused(path string) bool {
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return false
	}
	for _, dep := range info.Deps {
		if dep.Path == "devflow" {
			return true
		}
	}
	return false
}

// Never invoke an existing third-party launcher just to check its version.
func usageVersion(path string) string {
	info, err := buildinfo.ReadFile(path)
	if err != nil || info.Path != "devflow/usage" {
		return ""
	}
	out, err := output(filepath.Dir(path), path, "--version")
	v, ok := strings.CutPrefix(out, "pi-usage ")
	if err != nil || !ok || !stable.MatchString(v) {
		return ""
	}
	return v
}

func upgrade(target string, check bool) error {
	// mise invokes this independent module with go -C packaging/upgrade.
	root, err := filepath.Abs("../..")
	if err != nil {
		return err
	}
	dir := os.Getenv("PIG_INSTALL_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(home, ".local", "bin")
	}
	if !filepath.IsAbs(dir) {
		return errors.New("PIG_INSTALL_DIR 必须是绝对路径")
	}
	dest := filepath.Join(dir, "pig")
	usage := filepath.Join(dir, "pi-usage")
	previous := make(map[string]string)
	for _, path := range []string{dest, usage} {
		previous[path], err = installedDigest(path)
		if err != nil {
			return err
		}
	}
	current, err := moduleVersion(root, pigModule)
	if err != nil {
		return err
	}
	installed, err := binaryVersion(dest)
	if err != nil {
		return err
	}
	pinned := target != ""
	if !pinned {
		target, err = latest(releases)
		if err != nil {
			return fmt.Errorf("读取官方版本失败，可用 --version 指定版本：%w", err)
		}
	}
	if !stable.MatchString(target) || !stable.MatchString(current) {
		return fmt.Errorf("仅支持 v主版本.次版本.修订号 格式的正式版本，当前 %q，目标 %q", current, target)
	}
	label := installed
	if label == "" {
		label = "未安装"
	}
	fmt.Printf("PiG 仓库 %s，安装 %s（%s），目标 %s\n", current, label, dest, target)
	companion := usageVersion(usage)
	if companion == "" {
		fmt.Printf("未检测到融合版配套的 pi-usage（%s）。\n", usage)
	} else {
		fmt.Printf("pi-usage 安装 %s（%s）。\n", companion, usage)
	}
	if older(target, current) || (installed != "" && older(target, installed)) {
		return errors.New("目标版本低于仓库或安装版本，已停止以免降级")
	}
	if check {
		return nil
	}
	if !pinned && current == target && installed == target && companion == target && fused(dest) {
		fmt.Println("已是当前融合版本，无需升级。")
		return nil
	}

	stage, err := os.MkdirTemp("", "devflow-upgrade-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	work := filepath.Join(stage, "devflow")
	if err := snapshot(root, work); err != nil {
		return err
	}
	// Keep the original manifests to detect edits made while tests were running.
	for _, name := range []string{"go.mod", "go.sum"} {
		if err := copyFile(filepath.Join(work, name), filepath.Join(stage, name)); err != nil {
			return err
		}
	}
	if err := build(work, target); err != nil {
		return err
	}
	for _, name := range []string{"go.mod", "go.sum"} {
		if !sameFile(filepath.Join(root, name), filepath.Join(stage, name)) {
			return fmt.Errorf("构建期间 %s 已变更，保留本地修改，取消安装", name)
		}
	}
	for path, before := range previous {
		if now, err := installedDigest(path); err != nil || now != before {
			return fmt.Errorf("构建期间 %s 已变更，取消安装", path)
		}
	}
	return publish(root, work, func() error {
		fmt.Println("验证通过，正在安装融合版。")
		return run(work, "sh", "packaging/install-pig.sh", "--replace")
	})
}

func build(work, target string) error {
	fmt.Printf("准备官方 PiG %s 和配套 SDK。\n", target)
	// Download by exact tag. Apply patches only to the build script's private copy.
	raw, err := output(work, "go", "mod", "download", "-json", pigModule+"@"+target)
	var mod struct{ Dir, Version, Error string }
	if decode := json.Unmarshal([]byte(raw), &mod); err != nil || decode != nil || mod.Dir == "" || mod.Version != target {
		return fmt.Errorf("无法下载 PiG %s，请检查 Go 模块源。%s", target, mod.Error)
	}
	sdk, err := moduleVersion(mod.Dir, sdkModule)
	if err != nil {
		return err
	}
	fmt.Println("配套 SDK", sdk)
	if err := run(work, "go", "mod", "edit", "-require="+pigModule+"@"+target, "-require="+sdkModule+"@"+sdk); err != nil {
		return err
	}
	if err := run(work, "go", "mod", "tidy"); err != nil {
		return err
	}
	for name, want := range map[string]string{pigModule: target, sdkModule: sdk} {
		if got, err := moduleVersion(work, name); err != nil || got != want {
			return fmt.Errorf("%s 未能锁定到 %s", name, want)
		}
	}

	fmt.Println("检查交接补丁与上游源码。")
	patch := filepath.Join(work, "packaging/pig-handoff.patch")
	if err := run(mod.Dir, "git", "apply", "--check", "--whitespace=error", patch); err != nil {
		return fmt.Errorf("交接补丁与 PiG %s 不兼容，请适配 packaging/pig-handoff.patch 后重试：%w", target, err)
	}
	// The installed pig may itself be an older fusion. Bootstrap the matching
	// stock host for both the source-extension suite and the native builder.
	stock := filepath.Join(filepath.Dir(work), "pig-stock")
	if err := run(mod.Dir, "go", "build", "-mod=readonly", "-buildvcs=false", "-trimpath", "-o", stock, "./cmd/pig"); err != nil {
		return err
	}
	for _, key := range []string{"DEVFLOW_PATCHED", "DEVFLOW_BUILT", "PIG_SOURCE_ROOT"} {
		os.Unsetenv(key)
	}
	os.Setenv("PIG_BIN", stock)
	fmt.Println("验证原版 PiG 与源码扩展。")
	if err := run(work, "sh", "packaging/go-tasks.sh", "check"); err != nil {
		return err
	}
	if err := run(work, "sh", "packaging/build.sh"); err != nil {
		return err
	}

	bin := filepath.Join(work, "dist/devflow")
	if v, err := binaryVersion(bin); err != nil || v != target || !fused(bin) {
		return fmt.Errorf("构建产物缺少 DevFlow 或版本与 %s 不一致", target)
	}
	usage := filepath.Join(work, "dist/pi-usage")
	if usageVersion(usage) != target {
		return fmt.Errorf("构建产物缺少 pi-usage 或版本与 %s 不一致", target)
	}
	os.Setenv("DEVFLOW_BUILT", "1")
	os.Setenv("PIG_BIN", bin)
	fmt.Println("验证融合版自动交接、压缩前检查点及任务恢复。")
	if _, err := exec.LookPath("expect"); err != nil {
		fmt.Println("未安装 expect，终端伪终端测试会跳过，仍执行 RPC 测试。")
	}
	if err := run(work, "go", "test", "-mod=readonly", "-count=1", "./integration"); err != nil {
		return err
	}
	if err := os.Link(bin, filepath.Join(work, "packaging/pig")); err != nil {
		return err
	}
	return os.Link(usage, filepath.Join(work, "packaging/pi-usage"))
}
