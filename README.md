# DevFlow

PiG 的 Go 扩展，当前是**手动派发、只读、内存会话**的第一版。PiG 负责模型、工具执行和历史。DevFlow 只选择角色会话、追加明确共享的内容并记录可选的关键事件。

已验证 PiG 0.9.0（上游 Pi 1.7.0，构建 `3a5a35a`）和 Go 1.27.4。Go 模块要求 1.26 及以上。该版 PiG 使用 `github.com/MichaelKinsy/PiG/extensions/sdk`，升级宿主时须核对 SDK 模块路径和实际注册结果。

## 启动

先在 PiG 配置模型。从需要调查的可信项目目录运行，`-e` 仅为本次进程加载扩展。将路径换成实际检出目录。

```sh
pig -e /Users/cgosu/code/Go/devflow
```

本机 PiG 安装在 mise 管理的 Node 24.23.0 下。若当前目录的 `pig` shim 未激活，可直接执行：

```sh
mise exec node@24.23.0 -- pig -e /Users/cgosu/code/Go/devflow
```

在 PiG 内逐行执行以下示例。向角色派发任务会使用已选模型，可能产生费用。

```text
/devflow share 本轮只调查当前项目的启动流程
/devflow developer-test 找出入口文件和应用初始化顺序
/devflow docs-commit 根据公共目标拟一份文档大纲
/devflow share 文档只面向首次接手的维护者
/devflow developer-test 结合之前读到的入口，列出两个容易忽略的启动条件
/devflow status
/devflow reset
```

- `architect`、`developer-test`、`docs-commit` 各自按需创建一个 PiG 子会话。命令直接交给指定角色，结果通过宿主通知显示。普通聊天仍走 PiG 主会话。
- `share` 只追加明确输入的公共信息，各角色下次执行时收到尚未消费的部分。整个工作流的公共文本上限为 64 KiB。角色回复不会自动共享。
- 三个角色均只开放父会话已启用的 `read`、`grep`、`find`、`ls`。禁用子会话扩展发现和 MCP 工具。只读范围只约束这些子会话，主会话权限不变。读取工具仍受当前用户的文件访问权限支配。
- 一次只派发一个任务。模型、推理级别、父会话或可用查询工具变化后需要重置。结果未知时停止后续派发，核对后可用 `reset` 放弃旧上下文，不自动重放。
- `reset`、会话切换、树导航、扩展重载或退出会清空内存状态。首版未实现跨进程恢复、自动规划、写入和验收。请勿使用共享扩展进程的多客户端模式。

## 给 AI 读取的埋点

默认关闭。显式给出本机绝对目录，仅在受信任的项目派发或共享时创建日志。运行 `/devflow status` 查看当前文件或停录状态。

```sh
DEVFLOW_TRACE_DIR="$HOME/.local/state/devflow" mise exec node@24.23.0 -- pig -e /Users/cgosu/code/Go/devflow
```

每个工作流一个 JSONL 文件，按 `seq` 追加，单文件 2 MiB，保留一份 `.1` 轮转文件。不同工作流的旧文件需自行清理。文件只记录结构化事实，日志写入失败不影响角色派发。没有自动分析或向模型注入日志的步骤。

- `workflowId` 确定范围。按 `sessionKey` 查同角色的多次任务，按 `taskId`、`handoffId` 查一次派发和接收。`sessionReused` 和两个游标显示是否复用及公共增量范围。
- `turn.start` 和 `assistant.end` 使用任务内的 `requestId` 关联一次宿主回合。它不能区分底层网络重试。用量取自 PiG 助手事件，不推断服务端缓存命中原因。
- `tool.start`、`tool.end` 用任务内调用编号关联。原生 read 的 `fileKey` 和 `textKey` 分别对应请求路径和单段返回文本的工作流内带密钥指纹。请求行段不等于实际行段，返回文本相同也不能证明整个文件未变。
- `task.prompt_end` 表示提示执行的结果，`answered` 仅说明收到了助手答复。日志不记录原始路径、消息、工具参数正文、返回正文或密钥。模型标识和运行元数据仍可能敏感。

例如从同一工作流的日志中读取一次任务：

```sh
jq -c 'select(.taskId == "t3")' "$LOG_FILE"
```

## 验证

```sh
go vet ./...
go test -race ./...
mise exec node@24.23.0 -- pig install . --validate-only --json
mise exec node@24.23.0 -- sh -c 'PIG_BIN="$(command -v pig)" go test -race -count=1 ./...'
```

未传 `PIG_BIN` 时跳过宿主测试。集成用例启动真实 PiG RPC、临时项目和本机回环模拟模型，完成一次真实文件读取，核对开发 → 文档 → 开发 → 架构 → 重置后的请求历史、工具范围、请求次数和脱敏日志。无需线上模型或凭据。
