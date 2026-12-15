package devflow

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"devflow/internal/policy"
	"devflow/internal/roles"
	"devflow/internal/trace"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func (e *efficiency) approveShell(ctx sdk.Context, cwd, command string) error {
	if strings.TrimSpace(command) == "" {
		return errors.New("空命令")
	}
	if recursiveCommand.MatchString(command) {
		return errors.New("禁止另启代理或直接提交，请交回当前工作流")
	}
	if err := e.authorize(ctx, "shell", "允许在项目中执行这条命令？", fmt.Sprintf("%s\n%q", cwd, command)); err != nil {
		return err
	}
	return checkActive(ctx, cwd, "bash")
}

func fileDigest(cwd, path string) (string, error) {
	path, err := policy.Target(cwd, roles.Developer, path)
	if err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err = io.Copy(sum, f); err != nil {
		return "", err
	}
	return string(sum.Sum(nil)), nil
}

// The edit is already durable. An unapproved or failed validation must never
// earn a shell receipt or suggest that the mutation was rolled back.
func (e *efficiency) validateMutation(ctx sdk.Context, cwd, path, command string, r sdk.AgentToolResult) sdk.AgentToolResult {
	started := time.Now()
	status := "failed"
	defer func() {
		ms := time.Since(started).Milliseconds()
		e.report(trace.Event{Event: "sol.fusion", Status: status, ElapsedMS: &ms})
	}()
	fail := func(reason string) sdk.AgentToolResult {
		r.IsError = true
		r.Content = append(r.Content, sdk.ToolResultContent{Type: "text", Text: "[then_run:failed] 文件已修改，未回滚。" + reason})
		return r
	}
	before, err := fileDigest(cwd, path)
	if err != nil {
		return fail("无法核对写入内容")
	}
	if err := e.approveShell(ctx, cwd, command); err != nil {
		return fail(err.Error())
	}
	bash, err := sdk.CreateBashToolDefinition(cwd, nil)
	if err != nil {
		return fail("初始化验证工具失败")
	}
	if after, err := fileDigest(cwd, path); err != nil || before != after {
		return fail("文件在确认期间发生变化，已跳过命令")
	}
	value, err := bash.Execute(ctx, map[string]any{"command": command})
	if err != nil {
		return fail(err.Error())
	}
	result, ok := value.(sdk.AgentToolResult)
	if !ok {
		return fail("缺少验证回执")
	}
	code, known := exitCode(result.StructuredContent)
	result = e.reduce(ctx, command, result)
	if result.IsError || !known || code != 0 {
		r.Content = append(r.Content, result.Content...)
		return fail("验证未通过或缺少退出状态")
	}
	r.Content = append(r.Content, sdk.ToolResultContent{Type: "text", Text: "[then_run:succeeded]"})
	r.Content = append(r.Content, result.Content...)
	r.Details = map[string]any{"devflowValidated": true, "mutation": r.Details, "validation": result.Details}
	if e.files != nil {
		e.files.mu.Lock()
		e.files.validate(ctx, command)
		e.files.mu.Unlock()
	}
	status = "validated"
	return r
}
