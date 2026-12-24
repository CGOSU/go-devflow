# DevFlow（PiG Go 精简版）

DevFlow 是 PiG 的 Go 扩展，支持角色切换、扁平任务队列、工作流自动跨会话交接、大结果预览和只读调研子代理。当前宿主和 SDK 版本见 [go.mod](go.mod)。

日常开发无需先初始化项目，所有对话、思考过程、流式正文和原生工具卡片（`read`/`edit`/`write`/`bash`/`codemode`）都在 PiG 主会话中实时可见。

## 快速开始

### 新电脑从 GitHub 源码安装

准备 Git 和 Go 1.27 或更高版本。无需预装 PiG、mise 或下载发行包。若已通过 [pi-skill-config](https://github.com/CGOSU/pi-skill-config) 执行「配置本机」，可直接运行 `pig`，跳过安装步骤。

```sh
git clone https://github.com/CGOSU/go-devflow.git devflow
cd devflow
sh packaging/build.sh --install
export PATH="$HOME/.local/bin:$PATH"
pig
```

首次启动后输入 `/login` 登录，再输入 `/devflow status` 检查。输入 `/devflow` 打开面板。在终端用 `pi-usage today` 查看当天用量。

安装脚本按 [go.mod](go.mod) 获取 PiG 源码，临时编译构建工具，在本机编译并验证内置 DevFlow 的 `pig` 和 `pi-usage`。安装完成后可在任意目录运行，无需登记源码扩展。

- 默认写入 `~/.local/bin`。可用 `PIG_INSTALL_DIR="$HOME/bin" sh packaging/build.sh --install` 指定其他目录。脚本不会修改 shell 配置。请把对应的 PATH 设置加入 shell 启动文件，用 `type -a pig pi-usage` 核对顺序。
- 安装时保留已有的不同版本或符号链接。需要升级融合版时，按下节操作，避免使用上游 `pig update`。
- 如果此前装过源码扩展，可先在原仓库用旧宿主执行 `pig remove .`，避免启动时继续查找旧源码路径。

### 在源码仓库中同步 PiG 官方升级

在 DevFlow 仓库根目录运行 `mise run upgrade`。需要 Go、Git 和现有构建工具链。只想查看官方稳定版、仓库版本和安装位置时使用 `mise run upgrade -- --check`。

1. 从 [PiG 官方发布页](https://github.com/Pi-in-Go/PiG/releases/latest) 获取最新稳定版本，按该版本的 `go.mod` 选择配套 SDK。仓库、已安装的融合版与 Go 版 `pi-usage` 均为目标版本时直接结束。
2. 在临时目录复制当前工作区源码（包含未提交改动），更新依赖，检查交接补丁，编译目标版本的原版 PiG。先检查源码扩展和竞态，再构建融合包并验证交接、压缩前检查点、重试与恢复。安装了 `expect` 时也会跑终端界面测试。
3. 全部通过后写回 `go.mod`、`go.sum` 和本机 `dist/` 产物，并备份、替换 `pig` 与 `pi-usage`。设置 `PIG_INSTALL_DIR` 可指定其他绝对目录。旧版分别保存在安装目录下的 `pig.backup.*` 和 `pi-usage.backup.*`，过程中不会自动提交改动或重启正在运行的会话。

补丁冲突、依赖下载或测试失败时保留原版本。补丁需要适配时修改 [pig-handoff.patch](packaging/pig-handoff.patch) 后重跑。指定版本或重建同一版本可用 `mise run upgrade -- --version v0.9.5`，禁止降级。重启 PiG 后用 `/devflow status` 确认「压缩前检查点」已启用。

### 开发者使用已有 PiG 加载源码

准备好 Go 1.27 及与 [go.mod](go.mod) 对应的 [PiG](https://github.com/Pi-in-Go/PiG/releases)。先在终端运行 `pig version`，核对第一行的宿主版本。若有多份 PiG，可用 `type -a pig` 检查启动顺序，或设置 `PIG_BIN` 为指定宿主的绝对路径供 mise 的源码安装和构建任务使用。

在仓库根目录执行一次安装。推荐使用 mise，它会先检查 SDK 引用并试启动扩展，验证成功后才登记源码路径。

```sh
mise run install
# 未使用 mise 时执行
sh packaging/install.sh
```

之后在**任意项目目录**直接运行 `pig` 即可自动加载 DevFlow，无需传 `-e` 参数：

```sh
cd /path/to/your-project
pig
```

- 在 PiG 输入框中执行 `/devflow status` 验证加载，输入 `/devflow` 打开面板。无需先初始化。只有 `/devflow` 是顶层斜杠命令。
- 从 0.9.0 升级时，同时更新宿主与本仓库，退出旧进程并重新启动 `pig`。如果 `pig list` 已显示当前仓库路径，保留原有登记即可。之后只改扩展源码可用 `/reload` 重载。
- 找不到命令时，先用 `pig list` 核对源码路径，再到仓库根目录执行 `pig install --validate-only .` 查看编译和注册结果。直接执行 `pig install .` 只登记路径。
- 如需卸载：在仓库目录执行 `pig remove .`（或 `mise run uninstall`）；
- 需要自动交接时，使用融合包，或在仓库目录执行 `mise run dev`。默认会临时编译带交接补丁的 PiG，用 `-e` 加载工作区源码，支持 `/reload`。显式设置 `PIG_BIN` 时直接使用指定宿主。仅将源码扩展安装到原版 PiG 0.9.5 时，工作流会留在原会话继续派发。用 `/devflow status` 查看支持状态。

### 构建独立融合发行包

融合构建默认从 `go.mod` 指定的 PiG 源码临时编译宿主。执行 `mise run build` 时可通过 `PIG_BIN` 指定同版本的已有宿主。构建和默认开发入口均需要 Git，在临时目录对 PiG 源码副本应用[交接补丁](packaging/pig-handoff.patch)，不会修改 Go 模块缓存中的源码。升级 PiG 时需复核工具结果落盘到压缩之间的事件顺序、终端界面派发扩展命令，以及 RPC 关闭旧会话后初始化新会话的流程。

构建后可本地运行 `dist/devflow` 和 `dist/pi-usage`，分发时使用 `dist/devflow-<系统>-<架构>.tar.gz` 和对应的 `.sha256`。构建会在临时目录解压并验证安装流程。

```sh
mise run build
./dist/devflow
./dist/pi-usage --version
```

### 在终端查看会话用量

`pi-usage` 默认按模型汇总本地今天的记录。日期支持 `today`、`yesterday`、`7d`、`YYYY-MM`、单日、含起止日期的区间和 `all`。用 `--help` 查看完整选项。

```sh
pi-usage --update
pi-usage today --details
pi-usage 7d --group-by project
pi-usage all --project StratGauge --group-by workflow
pi-usage all --workflow wf_123456789abc --json
pi-usage 2026-12-01 2026-12-23 --model provider/model --group-by date --output bill.svg
```

终端默认显示总 Token、费用、输入缓存命中率、执行时间和分组表。同一供应商的模型共用一个表头，重名项目保留路径。费用按美分显示，非零且不足一美分时标为 `<$0.01`。加 `--details` 可查看读写量、缓存节省、耗时、三级精简和各组四位小数的费用。终端会根据可用宽度缩减表格列，窄屏自动改为逐项显示。可用 `COLUMNS=60 pi-usage` 预览窄屏排版，`NO_COLOR=1` 关闭颜色。重定向时自动关闭颜色。

- **数据与缓存**。默认扫描 `~/.pig/agent/sessions` 下的会话和项目一级子目录。支持 `PIG_CODING_AGENT_DIR`、`PIG_CODING_AGENT_SESSION_DIR` 及原 Pi 同名的 `PI_*` 变量。新缓存默认为 agent 目录下的 `pi-usage.json`，只存统计和索引所需字段，不保存提示词、回复正文或工具输出。首次运行从 JSONL 建库，每次查询自动检查文件大小、修改时间和增删情况，追加的日志只解析新增部分。每小时、跨本地日期或指定 `--update` 时，额外校验所有会话文件的首尾指纹。可用 `--db` 或 `PI_USAGE_DB` 指定独立缓存。旧的 DuckDB 数据库保持原样，只有数据库而没有源日志的记录无法重建。
- **用量与费用**。统计助手、工具、压缩摘要、分支摘要和子代理用量，分叉复制的相同记录只计一次。输入缓存命中率为 `cacheRead / (input + cacheRead + cacheWrite)`。费用取自日志，区分服务商上报、估算和缺价。缓存节省用同次请求的普通输入单价计算读写缓存的等价成本，再扣除实际记录的读写费用。缺少单价时显示可估算的请求数。负值表示写入成本高于节省额。
- **跨会话时间**。自动交接沿用工作流 ID。按此 ID 汇总时累计各会话的运行时长，排除交接等待和用户离开时间。新版本在每轮结束后写入 `devflow.usage.v1`，旧记录以同日不超过 5 分钟的相邻事件间隔估算活跃时间。模型等待优先使用 `durationMs`。会话跨度按会话和本地日期分别计算首尾间隔后相加。
- **精简估算**。L1 统计首次预览，L2 和 L3 分别累计成功请求中压短的历史预览与已完成任务的只读结果，按约 4 字节一个 token 换算。三项描述不同阶段的流量，不能直接折成账单节省。同轮切换多个模型时，精简量归入最后回复的模型。旧日志可从预览头部回算 L1，缺少分级记录时 L2、L3 显示 `—`。JSON 中 `cacheHitRate` 取值为 0 到 1。
- **查看运行中的精简量**。每次成功回复使 L2 或 L3 的累计估算值增加时，DevFlow 将快照写入会话的 `devflow.usage.progress.v1` 私有条目，不发送给模型。重新运行 `pi-usage --details` 即可查看。每轮只取序号最大的快照，整轮结束后以 `devflow.usage.v1` 结算值为准。中断后保留最后一份已写入的快照。JSON 中 `measuredRuns` 为已结算轮数，有快照且尚未结算的轮数单列为 `pendingRuns`。

## 核心工具与角色

DevFlow 注册 5 个简洁顶层工具，原生读写和命令工具保持原名与原体验：

| 工具 | 用途 |
| --- | --- |
| `switch_role` | 切换或确认 `architect`、`developer-test`、`docs-commit`，应用对应模型与推理等级，解除恢复门 |
| `task_workflow` | 管理单一扁平任务队列：`plan`、`replan`、`request-replan`、`complete`、`block`、`status`、`resume`、`retry`。取消队列仅限用户执行 `/devflow cancel` 或在面板确认 |
| `devflow_obs` | 只读回查当前会话已归档的工具原文（`list` / `search` / `recall`） |
| `session_handoff` | 工作流待派发时可主动请求自动交接，补充关键决策和已排除路径。工作流外可准备交接包供 `/devflow fresh` 使用 |
| `devflow_research` | 隔离的只读子会话仅开放 `read`/`grep`/`find`/`ls`。调研满 2 分钟时提醒子会话汇总已有证据，满 3 分钟时中止并报告超时。即便超时或取消，宿主报告的用量及费用仍计入主会话统计。首轮预览的节省量单独估算 |

状态栏的「本次用时」从本次请求开始累计，工具调用和模型多轮响应都计入，结束后停表。工作流按当前任务的单次尝试计时，执行中自动换会话会接着计时，等待下一轮输入的空闲时间不计入。下一项任务或重试从零开始。「会话累计」只统计当前会话内的执行时间。

### 普通会话和工作流自动交接

融合包和默认的 `mise run dev` 已启用自动交接。更换宿主二进制后重启 PiG，在 `/devflow status` 中查看「普通会话自动交接」和「压缩前检查点」。两种会话都由宿主在消息和工具结果写入后检查，无需用户确认或模型主动调用工具。

#### 普通会话

未创建任务队列时也能自动换会话。已有暂停、待审阅、阻塞或结果未知的工作流仍受工作流规则约束。

| 上下文压力 | 已完成一批工具，仍需继续 | 模型已答复或在等用户补充 |
|---|---|---|
| 低于 80% | 沿用当前会话 | 沿用当前会话 |
| 80% 至不足 85% | 优先在原会话完成本轮 | 带背景切换，等待下一条用户输入 |
| 达到 85% 或 PiG 即将按阈值压缩 | 切换并自动续做一次 | 带背景切换，等待下一条用户输入 |

交接时保留最新用户要求、近期补充、助手可见进度、修改文件和检查回执，并按项目配置恢复角色。工具返回不代表验收通过。续做前先核对已有改动，执行时间接着累计。重开旧会话、切分支或重载扩展都不会自动重做。仅图片且没有文字目标、停止、异常、未确认职责或有排队输入时，不强制交接。为避免连续空转，自动续做刚启动就再次超过阈值时，优先保留宿主的压缩处理。

摘要由本地事件生成，无需额外请求模型。切换前不向模型添加进度消息或更改工具定义。新会话只带限长背景，服务商可能需要重新建立输入缓存。交接记录使用 `devflow.ordinary.checkpoint.v1` 和 `devflow.ordinary.received.v1`，不会创建工作流。原会话中的手动交接包仍可通过 `/devflow fresh` 确认。

#### 工作流

- **待派发时达到 80%**，DevFlow 会自动新建主会话并派发下一项任务。`retry` 和 `resume` 重新派发前也按 80% 检查。
- **任务执行中达到 85%**，DevFlow 会在这一批工具全部返回、结果写入会话后保存检查点，在新会话继续当前任务。用量在 80% 到 85% 之间时，优先让当前任务做完。
- **PiG 即将自动压缩时优先交接**。即使使用率低于上述阈值，只要工作流满足安全交接条件，DevFlow 也会在压缩前切换会话。
- 长任务可以在一批工具执行完毕后交接。新会话沿用当前任务编号、角色、验收条件和尝试次数，保留最近的用户补充、可见进度、工具调用标识、文件线索和返回状态。接手时先核对已产生的改动，避免重复操作。检查点不包含完整对话、私有推理、原始命令或工具输出。只有新会话首次接收匹配的检查点才能自动续做，重开历史会话不会重放。
- 模型也可以在下一项待派发时**主动调用 `session_handoff`**，附上需要保留的决策、试错记录和待确认问题，随后结束本轮。即使未达到用量阈值也会自动交接。

交接直接使用工作流目标、约束、已完成任务的摘要与验证、待办和依赖关系，无需额外调用模型。新会话按下一项任务重新应用角色设置并派发，旧会话保留历史，重新打开时不会重复派发已转交的队列。只在旧会话里暂存的模型配置不会跨会话生效。

自动交接要求项目信任、会话空闲、没有排队消息或活动工具。用户停止、待审阅、阻塞、结果未知、异常中断，或执行中的任务只回复文本等待用户时，均不会自动换会话。交接摘要上限为 32 KiB，完整工作流快照单独限制为 1 MiB，注入模型的工作流历史最多 24 KiB。无法安全切换时保留 PiG 的压缩和恢复机制，手动压缩与模型报错后的溢出恢复也不受影响。工作流外仍可用 `/devflow fresh` 预览并确认手动交接。

如果进程在切换中途退出，先查看新会话。**仅在确认新会话未接手时**，回到原会话，用 `/devflow status` 查看转出的工作流编号，再执行 `/devflow recover-handoff <工作流编号>` 找回并续派队列。正常交接无需此操作。

### 职责边界（统一在 `tool_call` 硬守卫）

工作流进入「待派发」后，模型应结束本轮，必要时可先调用 `session_handoff` 补充交接信息。DevFlow 在 `agent_settled` 时决定是否交接，再切换角色并派发下一项任务。待派发期间可只读检查、查询状态，不能自行换角开工、写文件、执行命令或提前报完成。已派发的任务只能由指定角色执行。暂停或重规划期间也会拦截执行类工具。未启用队列或已结束的工作流不限制正常切角。

如果 PiG 在两项任务之间因达到上下文阈值自动压缩，DevFlow 会在本轮正常结束后确认下一任务的角色并继续派发。只对压缩时已有就绪任务、且本轮结束时仍未变化的队列生效一次。手动压缩、切分支、重载、主动停止、待审阅和异常中断均不会触发这次续派。

PiG 完成本轮及其压缩、重试后，DevFlow 检查未结束的工作流。无法继续时会提示原因和恢复方式，同一状态下的提示只弹出一次。可随时用 `/devflow status` 或面板查看。若任务已派发但本轮未报告完成或阻塞，请先核对进度，再发送「继续当前任务」。DevFlow 不会自动重放该任务。

| 角色 | 职责与权限 |
| --- | --- |
| `architect` | 代码调研、方案设计与工作流规划。只允许只读工具（`read`/`grep`/`find`/`ls`/`ffgrep`/`devflow_obs`/`devflow_research`）、`switch_role` 与 `task_workflow` 的规划/查询动作，禁止写入、Shell、原生 `codemode` 与 MCP |
| `developer-test` | 连续完成调查、实现、验证与直接收尾。受信任项目下无需初始化即可写文件并直接跑测试；拦截 `git push` 与嵌套 RPC 代理启动 |
| `docs-commit` | 独立取证、文档与版本维护及经授权的 Git 收尾。禁止通过 `edit`/`write` 修改源码或构建文件（含符号链接），放行 `.md`/`.gitignore`/`.github/*` 等常规非源码文件；拦截 `git push` |

## 常用命令与显式输入

| 入口 | 行为 |
| --- | --- |
| `/devflow` 或 `/devflow panel` | 打开 5 页控制中心（操作、任务、角色、工程、技能），在角色页按 `m` 选模型与推理、按 `s` 保存到 `.devflow.json` |
| `/devflow status` | 查看当前角色、安全门、工作流进度、交接就绪状态、首轮预览统计和最近一次请求的动态精简量 |
| `/devflow role <角色>` | 手动切换角色并解除恢复门 |
| `/devflow fresh` | 预览已准备的 `session_handoff` 交接包，确认后调用 PiG `NewSession` 切入新主会话并自动注入交接背景 |
| `/devflow stop` / 输入 `停止工作` | 激活停止保护，仅允许只读观察直到输入 `继续` 或执行 `/devflow resume` |
| `/devflow resume` / `retry [--confirm-unknown]` / `cancel` | 恢复暂停工作流、派发就绪任务或继续重规划，确认核对后重试结果未知任务，或取消队列 |
| 输入 `重规划：<新方向>` | 记录工作流重规划方向（有活动任务时在任务完成后交架构师重排，空闲时立即切架构师重排） |
| 输入 `任务纠偏：<指令>` | 对当前执行中任务注入纠偏指令，不改变既定目标与验收 |
| `/devflow init` | 可选：生成版本 2 的 `.devflow.json`（日常使用不强制要求） |
| `/devflow project [configure]` / `skills [sync\|ack]` / `memory <词>` / `knowledge [词]` | 工程、mise 任务、本地技能清单、项目记忆查询与知识库索引或检索 |

## 安全门、动态精简与确定性护栏

- **3 个硬安全门**：
  1. **职责恢复门**在压缩、重启恢复或切分支后激活。只有调度器派发时确认指定角色，或通过 `switch_role`、`/devflow role` 确认职责后，才放行执行类工具。
  2. **用户停止门**：`停止工作` / `/devflow stop` 后仅允许只读与 `status`，直到显式 `继续` 或 `/devflow resume`；
  3. **未知结果门**：任务执行中异常中断或重启时标记为 `outcomeUnknown`，禁止自动重放，须核对副作用后执行 `/devflow retry --confirm-unknown`。
- **确定性护栏（零额外模型调用）**：`edit` 误传 `offset`/`limit` 拦截与重复匹配/重叠错误归类；连续 3 次重复只读/同错/纯 `status` 轮询附尾注纠偏，连续 6 次重复读或空转轮询中止本轮。

### 三级动态精简

受信任项目默认启用。在 `.devflow.json` 设置 `"observationPack": false` 可一并关闭三级精简。处理在本地完成，不调用额外模型。

| 层级 | 触发时机 | 发给模型的内容 |
| --- | --- | --- |
| L1 首轮预览 | `read`、`grep`、`find`、`ls`、`bash` 成功返回超过 6 KiB 的纯文本，架构师阈值为 8 KiB | 首尾、报错和退出码片段、归档编号和回查方式 |
| L2 历史预览 | 预览经过至少两次有效模型回复后，按节省量和重建缓存的成本决定是否合并精简 | 约 0.5 KiB 的固定首尾摘录和原归档编号。重建成本过高时保留预览 |
| L3 工作流交接 | 核对规划或任务完成回执后，等下一次派发、重规划、确认角色或用户追问再处理 | 按缓存重建成本选择是否将该阶段至少 2 KiB、未做 L1 预览的成功 `read`、`grep`、`find`、`ls` 正文换成可回查的短摘录。保留用户约束、任务结论、验收证据、失败、写入和回查结果 |

**缓存取舍**　L2 和 L3 共同评估改写历史的代价。从最近的候选消息向前逐个比较，按字节估算从改写位置到上轮请求末尾需要重建的内容，扣除本次精简量，重叠范围只计一次。尚未发送的新回复和工具结果不计入重建成本。只选择预计净收益最高且为正的方案，其他内容保留到后续请求再评估。

估算时用节省 16 次缓存读取的费用减去重建缓存的价差。上轮请求计费了缓存写入时，按写入单价计算重建成本，否则按普通输入单价计算。优先采用历史用量中的单价，其次使用模型配置。缺少价格时按缓存读取单价为普通输入的 5% 估算。已知窗口用量达到 75% 时，释放空间的权重提高到平时的 4 倍，80% 和 85% 的交接条件保持不变。

用量中带有 `cacheWrite1h` 的服务商（Anthropic 消息接口）按其保留时长判断缓存是否已过期：上轮写入了 1 小时缓存或未写入时按 1 小时计，否则按 5 分钟计，另留 30 秒余量。空闲时长取上轮回复的时间戳到最新消息的时间戳，低于服务商侧的实际空闲时间。前缀过期后本来就要重建，此时所有就绪候选一并精简。时间只取自消息记录，重放历史时得出相同结果。其他服务商不做过期判断。

任务完成当轮保留原有前缀。如果直接转到新会话，就无需在旧会话重建缓存。同一会话继续时，仅为选中的 L3 结果建立归档。若归档失败，保留对应原文并重新评估其余候选。上述预算用于选择时机，实际命中率和费用取决于服务商。

L2、L3 只改请求副本，保留会话日志、工具调用配对、系统消息和工具声明顺序。改动位置之后的缓存可能需要重建。已缩短的内容保持固定，后续追加消息可以继续复用前缀。状态栏和回合汇总显示 L1 的累计节省。`/devflow status` 单独列出最近一次请求的 L2、L3 条数和额外节省，按约 4 字节每 token 估算。窗口百分比仍由 PiG 根据实际用量更新，新增内容超过本次移除量时仍会增长。

**本地归档**随持久会话写入用户配置目录的 `devflow/state/<项目哈希>/observations-<会话哈希>/`，设置 `DEVFLOW_STATE_DIR` 时以该目录替代 `devflow/state`。归档含工具原文，按项目和会话隔离，使用私有权限明文保存。重启后可在同一会话回查，删除会话日志不会自动清除归档。`--no-session` 只使用内存。每会话最多 256 条、原文共 16 MiB、单条 4 MiB，L3 为新预览预留四分之一容量。归档不可用或容量不足时保留已有内容，升级前缺少原文的旧预览也会保留。

## 配置文件（`.devflow.json` 版本 2，可选）

兼容读取旧版 `version: 1` 中的角色模型与 `observationPack` 设置。默认不初始化即可在受信任项目中完整开发：

```json
{
  "version": 2,
  "workflowMode": "auto",
  "observationPack": true,
  "roles": {
    "architect": { "thinking": "auto" },
    "developer-test": { "thinking": "auto" },
    "docs-commit": { "thinking": "auto" }
  }
}
```

- `workflowMode`：`auto`（不超过 2 项任务默认跳过队列编排，除非 `orchestration: "required"`）、`on`（始终编排）、`off`（拒绝创建队列）。

## `skill-config` 与知识库联动

在受信任的项目中，DevFlow 会复用本机已有的 Pi 资源。启动和 `/reload` 时只检查本地文件，不下载包、不执行 Pi 插件，也不改动两边的配置。

### 查看技能

输入 `/devflow skills` 或打开面板「技能」页，查看本地入口、来源和清单差异。已加载的技能可以通过 PiG 的 `/skill:<名称>` 调用，例如 `/skill:golang-testing 检查回归用例`。DevFlow 根据当前请求、工作流任务、技术栈和角色推荐相关技能，正文按需读取。

- 同名技能优先使用 PiG 已加载的版本。DevFlow 补充 PiG 和 Pi 的用户级 `skills/`、用户设置中的技能路径、`~/.agents/skills/` 以及用户已登记且与清单匹配的 GitHub 包配套技能。Go 版自带角色路由，跳过旧版 `pi-init-role-routing`。
- 项目包仅复用清单匹配、固定提交与本地 HEAD 一致且明确列出的 `SKILL.md`。如需让融合版补充项目的 `.agents/skills/`，设置 `DEVFLOW_PROJECT_SKILLS=1`。用 `--no-skills` 或 `-ns` 关闭自动技能发现。设置 `DEVFLOW_SKILLS=off` 可单独关闭 DevFlow 的技能补充与推荐。
- 清单和 `/devflow skills sync`、`ack` 使用用户级 `skill-config`。优先使用 `DEVFLOW_SKILL_CONFIG` 指定的绝对目录，否则依次检查 PiG 和 Pi 用户配置（默认 `~/.pig/agent`、`~/.pi/agent`）中已登记的包。已有可用登记时无需重复安装。新机器可用 `pig install git:github.com/CGOSU/pi-skill-config` 登记。

### 查看公共知识库

每个会话首轮会把已核实的 `CGOSU/knowledge` 本地检出位置和 `skills/<分类>/<条目>/SKILL.md` 路径加入模型上下文，最多列出 256 项。索引只列路径，正文按任务需要读取。知识库独立于技能开关，不会把整库注册成技能。

- 输入 `/devflow knowledge` 刷新并查看本地索引。输入 `/devflow knowledge <关键词>` 或打开面板「工程 → 知识库」检索 Markdown 正文。
- 默认依次检查 PiG 和 Pi 用户设置中已登记且允许索引的知识库包，包括本地绝对路径。仅有缓存目录不会启用索引。也可以设置 `DEVFLOW_KNOWLEDGE_DIR` 指向指定检出的绝对路径。两种方式都会核实 Git origin，显式路径无效时不会回退到其他副本。

## 构建与验证

### AI 验证

按改动范围优先运行增量检查，交付前确认完整检查通过：

```sh
mise run lint . ./internal/...
mise run test . ./internal/...
mise run check
mise run build
PIG_BIN="$PWD/dist/devflow" DEVFLOW_BUILT=1 go test -count=1 ./integration
```
