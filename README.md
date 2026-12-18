# DevFlow

DevFlow 是 PiG 的 Go 扩展。每个工作流按角色复用三个 PiG 子会话，任务按顺序执行。PiG 管理模型、历史、工具、压缩和交互。DevFlow 管理角色权限、公共上下文增量、任务验收、检查点和可选事件记录。终端会根据明确的任务意图自动选择角色，普通聊天仍使用主会话。

## 快速开始

从可信项目目录启动独立发行版。下面的命令显式启用 PiG 内置 CodeMode 和常用工具。把可执行文件路径换成本机路径。

```sh
/Users/cgosu/code/Go/devflow/dist/devflow -e builtin:codemode --tools read,grep,find,ls,edit,write,bash,codemode,devflow_dispatch
```

也可以用 PiG 0.9.0 从源码加载，首次编译需要 Go 1.27 和模块依赖。

```sh
pig -e /Users/cgosu/code/Go/devflow -e builtin:codemode --tools read,grep,find,ls,edit,write,bash,codemode,devflow_dispatch
```

在宿主里选好模型并确认项目信任。模型调用可能产生费用。首次使用建议在临时项目体验以下流程。已有 `.devflow.json` 时先核对文件并跳过第一行。

```text
/devflow init
/devflow share 保持现有命令行参数兼容
/devflow plan 修复空输入时的报错，补回归测试和使用说明
/devflow next
/devflow status
/devflow run
```

`plan` 只调用架构师生成计划。查看任务、验收条件和回执要求后，用 `next` 执行一步或用 `run` 跑完剩余任务。已暂停的队列也可直接使用这两个命令。

## 自动选角

在可信项目的 PiG 交互终端里直接输入任务即可。DevFlow 优先用首行规则识别任务，已命中规则的请求和普通问候都跳过分类。每条输入最多派发一次。角色切换沿用已有的模型、工具权限和独立历史。要修改文件，请先初始化项目。

| 直接输入 | 实际处理 |
| --- | --- |
| 请帮我分析登录失败的原因 | 架构师 |
| 嗯规划实现、先规划再实现登录、按建议把接口对接好 | 复用架构师会话生成交接计划，等你核对后再执行 |
| 规划实现方案、按建议实现了吗 | 交由架构师分析，不创建执行队列 |
| 修复登录失败并补测试 | 开发测试 |
| 更新 README 的登录示例 | 文档提交 |
| 插件更新了，请帮我把这版移植到 Go | 交给架构师生成待审计划，不直接写入 |
| 第二个方案呢？ / 选 A | 紧跟架构师单项答复时回到该只读会话，不代表授权执行 |
| 继续 | 紧接已完成的单项任务时沿用角色；有计划、需核对或正等规划补充时给出下一步，不自动批准或重试 |
| 再审查一下登录流程 | 切回架构师并复用其会话 |

看到「交接规划」时，架构师会把调查依据、实现范围和验收要求写进任务。缺少关键决定时，按提示用 `/devflow plan <补充说明>` 回答。核对任务后用 `/devflow next` 执行一步，或用 `/devflow run` 执行剩余步骤。后续角色只接收自己的任务和已完成步骤的摘要。文档角色可以核对开发结果并按下面的提交规则收尾。

规则未覆盖但带任务意图的短句（如“刚才那个接口也弄一下”）会调用一次无工具分类，默认沿用主模型。仅发送首行（最多 384 字节）和上次角色标识，跳过常见敏感格式。可在 `.devflow.json` 顶层设置 `"routingModel": "provider/model"` 或 `"routingModel": "off"`。分类请求设 32 个输出 token、4 秒超时、零重试。结果只能引导调查、生成待审计划或回到主会话。失败时交给只读主会话。分类可能产生模型费用。

追问时留意状态栏：同一角色能沿用自己的历史，主会话只能通过 `devflow_dispatch` 的 status 取得公开摘要。模糊追问可能回到主会话或多一次分类请求。要准确接续，请用 `/devflow architect <补充>` 等明确角色。规划提出问题时用 `/devflow plan <补充>`（重排时用 replan）；可写角色提出问题时用对应角色命令明确补充，不把简短答复当成写入授权。

主模型仅能调用 read、grep、find、ls 和 `devflow_dispatch`。派发工具可查状态，或每轮在同一工作流内派发一次角色或计划。主模型请求派发可写角色时先确认，不能通过该工具运行、重排或重试队列。用户自己输入的 Shell 命令仍按 PiG 规则处理。RPC 客户端需响应 `extension_ui_request` 的 confirm，等待时可查看授权事件。

没匹配到的对话、图片、斜杠命令、Shell 输入和主会话流式追加由 PiG 处理。RPC 和非交互模式支持显式命令和主模型派发。可用 `/devflow architect`、`/devflow developer-test`、`/devflow docs-commit` 指定角色。有未完成队列时不插入新任务，先用 `/devflow` 查看和处理队列。

自动派发的输入和答复通过 PiG 自定义条目显示，随主会话的存储设置保存，不进入主模型的消息列表。单项答复只提取末尾结构化的公开结论和待确认问题，模型未给出有效标记时保留私有答复。跨角色约束用 `/devflow share` 共享，需要拆成多步并传递验收摘要时使用 `/devflow plan`。

## 控制中心

在 PiG 交互终端输入 `/devflow` 或 `/devflow panel`。打开面板不会初始化项目或调用模型。用左右方向键或 Tab 切页，上下选择。顶部显示阶段和完成进度，底部提示当前行按 Enter 的效果。按 d 看详情，Esc 逐层返回，a 回到操作页。取消面板内的输入或确认会回到原选项。

- **操作** 显示当前阶段、完成数和当前任务。按状态提供初始化、规划、单步、连续执行、重排、重试、共享和结束等入口。初始化、重试和结束前会要求确认。
- **任务** 默认选中当前步骤。按 Enter 查看任务、验收条件、工具回执和结果摘要。上下键滚动长内容。
- **角色** 分列显示生效模型和推理策略。选中角色后按 m 配置，按 d 查看完整模型标识、配置来源、职责与权限。队列空闲时按 Enter 输入并派发单项任务，有待处理步骤时按 Enter 只看详情。
- **工程** 只读展示技术栈、协作约定、记忆位置和本地 mise 任务。输入关键词查记忆或知识库。选择「配置项目」后由架构师生成待审计划。
- **技能** 列出技能入口、来源、候选角色和清单差异。浏览面板不写基准。按 Enter 查看差异后才能确认。
- **恢复** 在没有活动工作流时按更新时间列出当前项目的检查点、任务标题、阶段和进度。按 d 核对完整恢复编号。选择后只加载状态，跨父会话恢复仍需确认。

面板在派发前关闭。运行中使用 `/devflow stop` 请求中止。RPC 模式下 `/devflow panel` 使用宿主的简化选择框，非交互模式可用 `/devflow status` 查看文字状态。

## 运行状态栏

PiG 0.9.0 原生栏显示 token 用量和缓存命中率。DevFlow 通过事件计算 TPS，普通对话和角色任务共用底部的一行扩展状态。等待时显示计时，收到首段非空文本、推理或工具参数后切换到模型响应。执行工具时显示工具名或并行数量。角色任务还显示角色、工作流进度和模型。窄屏优先保留当前动作和 TPS。

- 状态栏左端显示本次派发的角色。角色变化时显示 `架构师 → 开发测试`，任务结束后保留最近一次派发。同角色继续时只显示角色名，普通对话显示 `主会话`。窄屏优先保留接手角色、当前动作、TPS 和 SoL。
- 自动选角和队列换人时，对话区会留下对应的角色记录。`/devflow status` 和面板「运行详情」分别标明最近派发和队列下一步。恢复检查点后沿用最近派发记录，旧版检查点从首次派发开始记录。
- `≈` 表示实时估算，优先用流式上报的输出 token 数，缺失时按每 4 字节约 1 token 粗估。结束后用本次请求上报的输出 token 数除以请求耗时，包含首包等待，不包含工具执行。未上报有效输出量时显示 `TPS —`。
- `首包` 是从本轮开始到首段有效内容的时间。`缓存 R/W` 是本次请求的缓存读取和写入 token 数。两项全为零或字段不全时显示 `—`，无法据此判断是否发生 cache miss。
- `SoL 省≈3.0k tok` 表示当前工作流累计精简约 3,000 个上下文 token。已启用但尚未精简时显示 `SoL 0 tok`。窄屏会缩短标签，优先保留当前动作与 TPS。
- `累计` 是本次会话内普通对话和角色任务的运行时间，包含工具执行。切换会话、切换分支、重载或重置时清空。工作流短编号用于辨认，恢复时使用详情中的完整编号。

## 在面板配置角色

1. 在 `/devflow` 的「角色」页选中架构师、开发测试或文档提交，按 `m`。直接输入提供方、模型 ID 或名称过滤，Ctrl+U 清空搜索。优先使用 PiG 当前会话限定的模型范围，未限定时列出宿主可用模型和从原版 Pi 补充的模型。
2. 按 Enter 选择模型，再选择该模型支持的推理等级。模型和推理都可选「跟随宿主」，推理还可选 `auto`。「当前」标出原有设置，箭头指向待选项。Esc 返回上一级，退出选择器不会写文件。
3. 按 Enter 选择「仅当前会话」或「保存到项目」。星号标出暂存的角色。按 `s` 一起保存暂存项，或在推理等级页按 Ctrl+S 直接进入保存确认。确认后写入当前项目的 `.devflow.json`，保留工具权限和持久化设置。尚未初始化时只创建只读、内存模式的配置。需要完整开发权限时请先执行 `/devflow init`。
4. 修改下次派发生效。仅调整推理时复用角色历史。切换实际模型会重建该角色的私有会话，保留其他角色、公共信息和队列。存在顶层 `model` 时，该固定模型仍优先，角色模型选择作为映射保留，等级仅列出双方都支持的值。

暂存项在会话切换、导航到其他分支、扩展重载或退出后失效。保存时会更新当前工作流的检查点。其他旧检查点仍需原来的配置才能恢复。

## 自动补充模型

在「角色」页按 `m` 搜索，或首次派发一个 PiG 找不到的角色模型时，DevFlow 自动从原版 Pi 补充缺失的对话模型。比如用 ChatGPT 登录 PiG 后，搜索 `6.3` 可选择 `openai-codex/gpt-6.3-astra`。模型目录只说明客户端识别该模型，实际使用仍由提供方核验账户权限。

- 同一提供方下，PiG 已有的模型和可见性设置优先。只有 PiG 已有可用模型、接口相同且请求地址明确的提供方才会补充。使用 `--models` 等限定了会话范围时，选择器仅列出限定的模型。
- 只读原版 Pi 的 `~/.pi/agent/models-store.json`，设置了绝对路径 `PI_CODING_AGENT_DIR` 时使用该目录。没有安装 Pi 也能使用。目录超过 4 小时或本地没有数据时，按需从 `https://pi.dev/api/models/providers/<提供方>` 获取内置提供方的公开目录。只发送提供方名称和模型类型，不发送登录信息、项目路径或会话文本。
- 缓存独立保存在系统用户缓存目录下的 `devflow/pi-catalog`。离线模式仅查本地，远端超时或返回无效目录时沿用缓存。补充模型沿用 PiG 的请求地址和登录方式，不采用外部目录的请求头。DevFlow 不改写 Pi 或 PiG 的模型配置与目录。
- 补充范围是 DevFlow 角色面板、角色派发和恢复。PiG 主会话的 `/model` 和 `--list-models` 仍显示原有目录。

## 工程、技能与记忆

| 入口 | 效果 |
| --- | --- |
| `/devflow project` 或「检查配置」 | 在可信项目读取本地工程信息，不执行项目命令，不读取业务环境变量文件 |
| `/devflow project configure` 或「配置项目」 | 让架构师根据用户级 skill-config 规划任务、手填配置、AI 验证规范和适用技能。审核计划后用 next 或 run，沿用原有路径和授权限制 |
| `/devflow skills` | 比对本地清单、匹配条件和可见入口，列出与上次确认的差异，不核验远程版本 |
| `/devflow skills sync` | 调用只读架构师按同步指南核查差异、保留项及处置建议。安装、卸载、切换来源与修改筛选均需另行处理 |
| `/devflow skills ack` | 记录本目录已查看的基准，在本机状态目录写入 skills.json。首次必须先查看，清单、入口或工程清单变化后需要重看 |
| `/devflow memory <关键词>` | 在 docs 下的 current-state、decisions、pitfalls、session-log 四份 Markdown 中查找，返回行号和摘要 |
| `/devflow knowledge <关键词>` | 仅查询本地知识库 skills 目录的 Markdown，最多扫描 2000 个目录项、256 个文件，返回前 6 处匹配 |

### 技能来源

优先使用 PiG 已发布的技能命令。在独立版未发现项目共享目录时，可设置 `DEVFLOW_PROJECT_SKILLS=1` 读取 `.agents/skills/<名称>/SKILL.md`。技能受项目可信状态和角色 read 权限限制。敏感项目可设置 `DEVFLOW_SKILLS=off` 关闭 DevFlow 技能兼容和推荐。独立版也识别 `--no-skills`。

用户级指南默认从原版 Pi 用户设置中已登记的 CGOSU/pi-skill-config 解析，支持 `PI_CODING_AGENT_DIR`，也可显式指定 `DEVFLOW_SKILL_CONFIG` 为包含 SKILL.md 和 references/catalog.json 的绝对目录。配置检查不安装扩展，不向 Pi 包缓存写入。清单损坏或排除条件无法确认时停用相关兼容入口，禁止确认异常基准。

兼容层只认本地文件。原版 Pi 项目包需来自用户清单，固定 GitHub 完整提交号，工作副本 HEAD 匹配，并在 `.pi/settings.json` 中明确列出技能文件。用户 skills 目录按清单精确名复用。不会执行包代码。语言和依赖按根目录、一级成员和常见工作区目录内的 go.mod、package.json、Cargo.toml 识别，最多 160 个目录。复杂工作区、动态模板与远端版本仍需人工核对。

每次依据角色与任务关键词选择最多 5 个入口，只发送名称、短描述和路径。正文通过原生 read 按需读取。目录和内容指纹随角色检查点保存，变化后再发，日志记录 `project.context` 的 updated 或 reused。技能是工作指引，不能授予工具权限。简单文案等微调在自动推理模式下可降低推理强度。回归复现、增量验证、视觉核验和记忆维护由角色指引执行，真实性仍需审阅。

### 验证凭证

解析项目内常见 mise TOML 文件、明确列出的任务 TOML 和直接可执行文件任务。任务列表只代表本地声明。优先使用适用的增量检查，例如 `mise run check:changed` 或 `mise run test:api ./internal/product`。识别 check、test、build、lint、typecheck 和相应子任务。支持普通路径参数，并按已知任务目录和路径限制提交凭证。预览、组合命令、未知任务、包含无法解析的配置或带参数开关的 mise 命令不会取得验证凭证。

开发步骤可要求 `verify` 回执。须在最后一次受管修改后通过可识别的检查，生成 `flow_verify` 回执。仅要求 `shell` 时保留原有行为。回执记录命令识别及成功退出，无法替代业务、视觉或测试覆盖率验收。

### 知识库边界

设置 `DEVFLOW_KNOWLEDGE_DIR` 为经核实的本地 CGOSU/knowledge 检出绝对路径。角色有 read 且存在项目记忆或知识库时可用 `flow_lookup`。按需本地检索，无后台索引或自动上传。项目记忆由具备文档写入权限的角色按项目约定维护。

用户明确执行 `/devflow knowledge append skills/<分类>/<条目>/SKILL.md <一行已验证经验>` 并在终端确认后，才会检查知识库来源、规则和干净状态，运行 `git pull --ff-only origin`。拉取失败或条目与规则改变时停止追加。仅向已有条目追加一条，提交和推送单独处理。提交前须复核内容与适用规则。请勿输入敏感资料，关键词过滤无法保证脱敏。

## 角色和工具

没有项目配置时仅允许读取和内存会话。需要修改文件时，建议在第一次派发前执行 `/devflow init`。若已启动未初始化的内存会话，请先保存所需结论，确认没有待办或未知副作用，再用 `/devflow reset` 结束当前角色会话后初始化。`init` 在当前目录独占创建版本 1 的 `.devflow.json`，启用持久化、自动推理等级和下表中的工具。实际权限取角色允许范围、配置和 PiG 已启用工具的交集。已有配置在可信项目里会自动生效。

| 角色 | 初始化后的权限 |
| --- | --- |
| `architect` | 调查、规划、审阅。只允许 read、grep、find、ls、受限的 architect_codemode 和 flow_git |
| `developer-test` | 开发与验证。可读、编辑、写文件，使用 PiG CodeMode，每条 Shell 命令须确认 |
| `docs-commit` | 文档与提交。可读，使用只读脚本，只写 md、mdx、rst、txt、adoc。可用 flow_git 核对变更，bash 权限只用于逐批确认提交指定文档或已验收文件 |

- 持久化项目或启用 CodeMode 的角色在宿主开放 bash、角色允许 read 时，架构师和文档角色可用 `flow_git` 查状态、工作区差异、暂存差异和最近 12 笔提交，限制输出 32 KiB。
- 文档角色用 `flow_commit_verified` 提交源码时，只接收当前工作流已验收开发步骤通过 flow_edit 或 flow_write 修改的文件。首次修改前须已跟踪且干净，修改后须通过单条可识别的测试或构建命令（如 `go test ./...`、`pnpm test`）。组合命令、仅通过 Shell 修改、新文件及已有未提交改动均不取得凭证。命令通过不能保证测试覆盖了每个文件。
- 先在同一次文档任务用 `flow_git` 的 diff 显式列出文件，再指定路径和说明分批提交。每批单独确认，批准后重查内容、文件模式和索引，使用 `git commit --only` 保留无关暂存。提交不会触发 DevFlow 推送。
- 配置的 `roles.<角色>.tools` 使用宿主工具名。写入工具在子会话内显示为 `flow_edit` 和 `flow_write`。只允许项目内普通文件，拒绝隐藏路径、符号链接、多重硬链接和 AGENTS.md、CLAUDE.md。文档提交使用 Git 的显式路径和 `--only`，提交前请核对这些文件里已有的改动。
- 架构和文档脚本仅暴露已授权的本地查询工具。单次脚本限制为 60 秒、64 MiB、256 次查询、8 KiB 文本输出。开发角色可在 tools 中逐项加入宿主已启用的 `mcp__server__tool`。默认不启用 MCP。
- 工具限制用于可信项目内的职责分工。读取工具有本机用户的读取权限。批准 Shell、Git 钩子或外部 MCP 工具可能影响项目目录以外的数据。开发角色会拦截常见的嵌套 RPC 启动和直接提交、推送写法。获批的通用 Shell 仍可运行任意脚本。
- 顶层 `model` 可统一指定 `provider/model`，优先于角色的 `model`，都省略时沿用宿主模型。角色的 `thinking` 可选 off、minimal、low、medium、high、xhigh、max、auto，省略时继承宿主。auto 按角色和任务特征选择，实际等级以 PiG 支持为准。
- 配置、父会话、模型、推理等级或启用的工具变更后，旧权限范围内的工作流不能直接继续。请勿在多个客户端之间共享同一个扩展实例。

## 角色会话的 SoL 优化

`/devflow init` 默认开启以下四项。已有项目设置了 `persist: true` 且未写 `sol` 时也会启用，无需重建项目。内存模式默认关闭。配置放在 `.devflow.json` 顶层，下面仅展示这一项。显式写出 `sol` 后，未列出的功能开关视为关闭，`"sol": {}` 关闭全部四项。

```json
{
  "sol": {
    "observationPack": true,
    "observationPackExcludedTools": [],
    "evidencePreservingReducer": true,
    "onlineContextCompact": true,
    "actionFusion": true,
    "cacheWriteReadRatio": 12.5
  }
}
```

| 功能 | 生效范围和边界 |
| --- | --- |
| ObservationPack | 有兼容脚本入口时，成功的大型纯文本首次进入模型历史前就生成可回查预览，不在后续轮次改写这份结果。无兼容脚本时沿用旧的延迟精简。 |
| Evidence Preserving Reducer | 开发角色直接调用 `flow_bash` 或写后验证时，对已识别的构建和测试日志在本地提取行号、原句和退出码。要求输出至少 4 KiB、原文完整且不超过 600,000 字节。发现疑似凭据、失败没有诊断依据、归档失败或收益不足时沿用 PiG 返回内容。 |
| Online Context Compact | 同角色下一次派发前，结合窗口压力、近期增长、队列剩余同角色步骤和上次压缩成本做估算。仅当 PiG 允许自动压缩且会话空闲时调用原生压缩，可能产生一次摘要费用。不会中断任务或另发继续消息。该轮尝试压缩后跳过旧的延迟精简。 |
| Action Fusion | 有 Shell 权限的开发角色直接调用 `flow_write` 或 `flow_edit` 时，可附带 `"then_run": {"command": "go test ./..."}`。命令单独确认，成功后分别提供 change 和 shell 回执。若拒绝、文件在确认期间发生变化或验证失败，保留修改并报告失败。CodeMode 中请分开调用。 |

### 首轮预览和回查

启用 `sol.observationPack` 后，角色和宿主都须允许 Code Mode。开发角色在启用 MCP 工具或宿主使用 `codemode.mode: only` 时保留原生执行器，不启用新回查。架构师和文档角色沿用只读沙箱。主模型没有回查入口。

- 处理大于 8 KiB、至多 4 MiB 的成功纯文本：`read`、`grep`、`find`、`ls`、退出码为 0 的 `flow_bash` 及对应角色的脚本输出。可用 `observationPackExcludedTools` 按实际工具名排除。失败、图片、写入和验证回执不做首轮精简。已由日志筛选器处理的命令不再重复打包。
- 模型看到首尾、关键诊断和 `df_` 编号，脚本中的查询仍返回实际原文。查询结果即使没打印，也可在父脚本成功、回执核对后由后续脚本检索。不能恢复 PiG 本身已经截掉的内容。
- 新归档仅在**同一角色的本次派发**中可用，不在磁盘另存原文。每次派发最多 256 项、16 MiB，空间不足回到原输出规则（只读脚本仍限 8 KiB）。派发结束后释放，后续任务、其他角色或重启后不能用旧编号取回。预览及主动打印的回查内容仍可能进入会话历史。回查不是新读取或验收凭证。

脚本内示例，搜索和分页使用 UTF-8 字节偏移，列表按项偏移。搜索按单行字面量匹配，`line` 从 1 开始；单页回查至多 4 KiB，未结束时用 `nextOffset` 继续。

```js
const { items } = await tools.devflow_obs_list({})
if (items.length) {
  const { id } = items[0]
  const { matches } = await tools.devflow_obs_search({ id, query: "Error" })
  if (matches.length) text(await tools.devflow_obs_recall({ id, offset: matches[0].offset }))
}
```

PiG 不单独显示子会话工具卡片，因此终端在角色答复前逐项显示首轮估算。原文与包含回查提示的预览分别按字节数除以 4 向上取整，嵌套归档只计次数。用 `/devflow status` 或「操作 → 运行详情」查看本工作流累计，节省比例按总节省量除以总原文量计算。统计独立于日志开关，随工作流检查点恢复，旧记录未记录的预览不补算。统计不进入模型请求，未扣除回查和额外模型开销，不等于实际账单或缓存命中率。

### 旧归档与日志筛选

没有兼容脚本时，延迟精简仍只考虑超过 10 KiB 的成功文本，至少保留两次后续助手响应；在角色下次接任务时，预计收益足够才替换旧上下文。不会处理脚本或召回结果。

旧归档和筛选日志的原文保存在当前角色的 PiG 会话中，与 `df_` 编号不互通。工具 `obs_recall` 接受 `id` 和可选的 UTF-8 字节偏移 `offset`，每次最多返回 16 KiB，下一页从返回范围的结束位置开始。持久化恢复后原角色可继续取回，文件已变化时应重读最新版本。请按敏感数据保护角色会话。

`cacheWriteReadRatio` 是缓存写入相对读取的估算单价倍数，默认 12.5，可设为 0。调整历史可能导致后续前缀失效，实际成本以提供方统计为准。重启后会重新积累请求次数和窗口增长数据。

默认不调用额外的日志筛选模型。如需启用，在 `sol` 内指定 `"reducerModel": "provider/model"`，使用 PiG 已注册的模型。日志预览和原文均至少 16 KiB 且匹配超过 10 行诊断时，最多发送 4 KiB 的候选行，可能包含项目数据。敏感词过滤无法保证脱敏。只接受候选行号，原句由本地提取，模型失败或返回无效行号时保留 PiG 输出。

## 任务和交接

| 命令 | 行为 |
| --- | --- |
| `/devflow auto <任务>` | 同样区分单角色和交接规划。单独输入“继续”时提示指定操作，其余未匹配任务默认交给开发测试 |
| `/devflow architect <任务>` 等 | 直接指定三个角色之一。单次任务返回答复，仅转发明确标记的公开摘要 |
| `/devflow share <信息>` | 追加公共约束。每个角色下次仅收到未消费的部分 |
| `/devflow plan <目标>`、`replan <约束>` | 生成队列，或保留已完成步骤并重排后续任务 |
| `/devflow queue <JSON 数组>` | 手工录入计划，省去规划模型调用 |
| `/devflow`、`/devflow panel` | 打开控制中心 |
| `/devflow status` | 文字进度、角色游标、恢复编号、日志位置 |
| `/devflow stop` 或 `pause` | 请求取消，已发生的操作不会回滚 |
| `/devflow continue` | 继续暂停的队列，或重新尝试阻塞步骤。先核对已产生的副作用 |
| `/devflow list`、`resume <完整编号>` | 列出最近 12 个可用检查点，或恢复一个工作流。恢复本身不派发任务 |
| `/devflow retry --confirm-unknown` | 核对未知结果后，清除受影响角色的旧会话并显式重试，随后继续队列 |
| `/devflow reset` | 关闭当前工作流并释放会话，正常关闭的检查点不可再恢复，磁盘记录保留 |

手工队列示例可直接粘贴到 PiG。

```text
/devflow queue [{"role":"developer-test","task":"修复空输入并补测试","check":"相关测试通过","require":["change","shell"]},{"role":"docs-commit","task":"在 README 补充空输入示例","check":"示例与实际行为一致","require":["change"]}]
```

计划最多 32 步，每步须有验收条件。只有执行者返回 complete、无待确认项、非空摘要、至少一次成功工具调用、无工具错误且满足指定回执时才推进。可要求 read、change、shell、verify、commit。只读脚本中实际成功的查询可满足 read，纯计算、脚本自述、仅查归档或父脚本失败均不算。回执证明某类工具成功执行，业务正确性仍依赖测试和审阅。单次手动任务不经过计划验收。单项答复有待确认问题或工具失败时显示「需核对」，不会自动重试。

完成的计划步骤自动共享最多 1536 字节的摘要，来源角色跳过自己的摘要。公共内容累计上限 64 KiB，接收计划时预留交接空间。同角色复用历史但仍可能按需重读文件。进程内每个角色最多跟踪 64 个原生 read 路径的大小和修改时间，变化时追加提醒。此检查无法发现保持大小和时间戳不变的内容替换，重启后不保留文件索引。

## 持久化和事件

`persist: true` 时，工作流在派发前写检查点，PiG 管理角色历史。macOS 默认目录为 `~/Library/Application Support/devflow/state`，可用绝对路径 `DEVFLOW_STATE_DIR` 覆盖。记录按项目区分，包含任务、公共文本和子会话原文，应按敏感数据保护。主会话的 `--no-session` 不关闭单独启用的 DevFlow 持久化。

退出后在相同项目和权限配置下用 `list`、`resume` 找回工作流。跨父会话需要确认。已有实例持锁时拒绝并发恢复。发生断线、取消或进程中断时，未确认的执行标为 unknown，不会自动重放。先核对工作树、测试或外部系统，再决定是否重试。

结构化埋点默认关闭。启动前设置本机绝对目录。

```sh
export DEVFLOW_TRACE_DIR="$HOME/.local/state/devflow/traces"
```

每次运行按工作流写 JSONL，2 MiB 轮转并保留一份 .1。日志失败不阻断任务。无需分析服务，DevFlow 不会把日志注入提示词。

- `route.decision` 记录规则、语义分类或原生派发来源，`workflow.reused` 记录复用。`authorization.wait` 到 `authorization.end` 是等待授权的时间，结果为 approved 或 denied。工作流创建前的事件按 runtimeId 关联。
- 用 workflowId 跨恢复关联工作流，用 runtimeId 和 seq 确定一次运行内的顺序。step、attempt、taskId、handoffId 将队列和角色交接关联起来。
- sessionKey、sessionReused、fromCursor、toCursor 表示会话和增量范围。context.stale_read 标记文件过期提示。原生 read 的 fileKey、textKey 是单份运行日志内的带密钥指纹。不会为计算指纹重新读文件。
- turn.start 和 assistant.end 通过任务内 requestId 关联。首段文字延迟、工具耗时、上下文用量、重试与压缩事件用于定位开销。usage 按 PiG 报告记录 input、output、cacheRead、cacheWrite，不能据此直接判定缓存未命中的原因。
- `assistant.end` 记录首段有效内容和首段文字的延迟。`task.metrics` 记录角色任务的模型轮次、工具调用数、耗时和采样时整个 Go 进程的堆分配量。堆分配量不等于进程常驻内存。额外的日志筛选和压缩调用分别看 `sol.reducer_request` 和 `sol.compact`。
- `sol.pack`、`sol.recall`、`sol.reduce` 和 `sol.fusion` 通过 taskId 和 sessionKey 关联角色任务。用 beforeBytes、afterBytes 核对内容长度，estimatedSavedTokens 是上下文估计减量，实际计费用量请看 usage。
- 不记录消息、路径、命令、工具参数或结果正文。模型名、工具名和运行元数据仍可能敏感。事件文件和检查点分开管理，旧文件需自行清理。

## 构建与验证

在源码仓库根目录核对并信任 `mise.toml` 后，可以用 `mise run dev` 从源码启动交互终端，或用 `mise run build` 生成 `dist/` 下的本机发行包。PiG 按目录名识别源码扩展，开发时仓库目录须名为 `devflow`。两个入口默认调用 `PATH` 中的 `pig`，也可用 `PIG_BIN` 指定 PiG 0.9.0 可执行文件的绝对路径。构建不需要模型凭据。下面的原生命令仍可独立使用。

本机已验证 macOS arm64、Go 1.27.4、PiG 0.9.0 和对应 SDK。构建使用 PiG Piglet 的 fused 模式，将 Go 扩展编进宿主。运行该扩展无需 Node，另行启用的外部插件或项目命令可能有自己的依赖。

```sh
export PIG_BIN="$(command -v pig)"
go mod verify
go vet ./...
go test -count=1 -race ./...
packaging/build.sh
PIG_BIN="$PWD/dist/devflow" DEVFLOW_BUILT=1 go test -count=1 ./integration
(cd dist && shasum -a 256 -c devflow-darwin-arm64.tar.gz.sha256)
```

构建脚本仅写入临时目录和 dist，生成可执行文件、带 PiG 许可说明的压缩包和校验文件。未设置 PIG_BIN 时跳过宿主集成测试。集成测试启动真实 PiG RPC、临时项目和本机模拟模型，验证请求前缀、工具声明、写入、测试、指定路径提交、权限拒绝、中断处理和跨进程恢复。线上模型的缓存命中率和速度需要用实际负载测量。

### AI 验证

修改后先核对差异和任务定义，确认可信后用 `mise tasks --hidden` 核对入口。按需用 `mise run fmt -- path/to/file.go` 格式化本次可写文件。只有整个包都允许修改时才用 `mise run fix -- ./internal/trace`（仅将 `interface{}` 替换为 `any` 并排版）。

用 `mise run lint -- ./internal/trace` 检查 gofmt、类型和 go vet，再用 `mise run test -- ./internal/trace -run '^TestTraceRotationAndFailure$' -v` 验证对应行为，确认确有用例运行。把示例替换为改动包、受影响调用方及相关用例。宿主通过进程加载扩展，不能仅按 Go 导入关系筛选；涉及宿主时显式设置 `PIG_BIN` 并测试 `./integration`。

失败后定位、定向修复并复验，提交前核对最终差异及结果。发布前、共享测试基础设施变更或影响范围不明时，用 `mise run check` 执行模块校验、全量 lint 和竞态测试；发布前还要按上面的命令构建并验证发行产物。报告失败及未执行的检查。
