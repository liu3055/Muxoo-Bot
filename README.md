# Muxoo-Bot

<p align="center">
  <img src="docs/appicon.png" width="72" alt="Muxoo-Bot"/>
</p>

**WorkBuddy 账号池与网关控制台** —— CodeBuddy 账号池管理 + OpenAI 兼容网关的跨平台桌面应用（macOS / Windows / Linux）。

> 把多个官方账号聚合成一个本地账号池，通过统一网关对外提供 `/v1/chat/completions` 服务；账号自动轮换、凭证保活、积分签到全部自动化。

**技术栈**：Wails v3 (beta.23) + Go 1.25 · React 18 + TypeScript + Vite · Zustand

**当前版本**：v1.0.23

**项目地址**：<https://github.com/liu3055/Muxoo-Bot>

**下载地址**：前往 [Releases 页面](https://github.com/liu3055/Muxoo-Bot/releases/latest) 下载对应平台的最新安装包。

> Muxoo-Bot 是独立维护的发行版本：应用内「检查更新」只认本仓库，与上游官方版本互不影响。

---

## 更新内容

### v1.0.23

**修复：官方客户端扫码授权的账号不出现在账号列表**

- 通过【接入账号】→【官方客户端】扫码保存的凭证（wbcreds）此前不进入账号页列表：
  仅在此通道授权过、没有账号池凭证的账号（如只用官方客户端登录的手机号账号）在列表里完全看不到，
  也无法点「设为客户端登录」切到它
- 现在账号列表会合并展示这类账号：带 `仅客户端` 标记，可查看详情、查余额、设为客户端登录、删除
  （删除时同步清理 wbcreds 凭证；同时存在于账号池与 wbcreds 的账号仍只显示一行，不会重复）
- 仅客户端账号（凭证存于 `wbcreds`，不写入账号池目录）与普通账号同权：网关选号/转发、
  `/healthz` 与网关状态统计、托盘「账号池」计数全部计入；立即签到、禁用/启用、旅行/保活/成长任务、
  批量任务、余额巡检与刷新、领取积分明细、官方用量、日报与 MCP 账号池汇总也都包含它们，
  凭证读取与刷新写回各自的 `wbcreds` 文件，不会写入或覆盖账号池目录
- 【官方客户端】扫码成功后立即广播账号变更，列表无需重启即可看到新账号；说明文案同步更新
- 修复切到「仅客户端」账号时被误判「跨通道切换」而拒绝：官方登录位（workbuddy.cn 域）没有 realm
  字段，此前被当成 cn 版与 workbuddy 版比较；现在 workbuddy 与 cn 同属国内版通道，只有切到国际版
  （global）才拒绝。通过预检后照常弹出会话勾选，勾选的会话会克隆/同步到目标账号
- 切号凭证来源优化：有官方登录快照时**始终优先写回快照**（即使 wbcreds 更新时间更晚），不再拿
  wbcreds 去切号——避免客户端启动刷新把 wbcreds 的 refresh token 轮换掉；wbcreds 留给账号任务/保活
  作为独立凭证链（重新扫码后由保活自动续期即可长期有效）。快照验证失败时仍会自动回退用 wbcreds 重试
- 保活/任务续期识别「wbcreds 已被官方客户端消费」（快照比 wbcreds 新）：不再拿已轮换失效的旧
  refresh token 去刷新（避免 12153 误标「需重新登录」），如实记为跳过并保持账号在线；官方客户端
  登录态与切号不受影响
- 切号成功后的 90 秒看护：WorkBuddy 启动后异步做「明文→密文迁移 + 首次 token 刷新」，实测存在
  切换瞬间验证通过、约 30~60 秒后客户端自己刷新失败并登出（弹「登录已失效」）的情况。现在后台
  持续观察登录位：稳定后补存客户端刷新后的最新官方登录快照；若目标账号随即被登出，自动回滚到
  切换前的登录备份并重启客户端，同时把目标账号标记为「需重新登录」并提示重新扫码授权

- 自动更新下载增加多通道回退：GitHub 直连超时/被重置时，依次改走 GitHub API 资产通道、gh-proxy 镜像，
  校验清单（checksums.txt）同样支持回退；连接失败自动重试，解决部分网络下「下载失败: dial tcp ... timeout」
### v1.0.22

**修复：切号稳定性补充 + 勾选会话同步回原会话（不再重复新建副本）**

- 登录位为空（客户端自行登出/登录位被删）时优先使用【官方客户端】扫码凭证（wbcreds）恢复登录，
  不再先写可能已过期的旧快照触发 401 再次登出
- 停掉客户端后再确认一次登录位：若已是目标账号则按同账号处理（不重写登录位、不克隆），
  兜底预检时登录位正处于删除/重写窗口读不到 uid 的竞态
- 新增会话族映射（`~\.buddybot\clientswitch\session_links.json`）：切号勾选会话时，目标账号已有同一会话的原会话
  → 直接把最新正文与元数据同步回原会话（保留原会话 id 与创建时间），不再新建副本；目标账号没有该会话
  才新建克隆并登记同一族。来回切换每边一个会话、内容双向同步
- 修复同一秒连续两次克隆时会话库快照文件名冲突

### v1.0.21

**修复：点「设为客户端登录」偶尔不生效（客户端不关闭，或重开仍是原账号）**

- 新版 Windows 客户端（5.13+）实际运行的是 `versions\<版本>\WorkBuddy-app.exe`（一个主进程加多个子进程），
  `Program Files\WorkBuddy\WorkBuddy.exe` 只是拉起后即退出的启动器
- 旧逻辑按配置路径查 `tasklist` 映像名，检测不到真实进程，切号时直接跳过「退出客户端」；
  旧的退出命令也只按启动器路径匹配进程，杀不掉真正在跑的客户端
- 结果旧客户端占着单实例锁继续停留在原账号，新写入的登录凭证不生效，重开也被顶回旧会话
- 现在按「安装根目录 + 产品名」识别整个客户端进程族：预检能正确判断客户端是否在运行；
  退出时结束全部相关进程并轮询确认退干净后再写凭证；重启直接拉起版本目录下的
  `WorkBuddy-app.exe --remote-debugging-port=<端口>`，不再经 `cmd start` 包一层启动器
- 同时补齐 `Program Files\WorkBuddy` 新版安装目录的自动探测
- **登录位路径对齐 5.13.1+**：官方已把登录位从 `%LOCALAPPDATA%\CodeBuddyExtension\Data\Public\auth\`
  迁到 `~\.workbuddy\auth\workbuddy-desktop.info`；旧实现一直写旧位置，官方根本不读。
  现在按官方迁移标记（`.migrated`）自动选用新路径，旧客户端仍回退旧路径
- 切走前把当前账号的官方登录位原文按账号存一份快照；之后切回该账号时若池内 refresh token
  已被轮换作废，直接用快照写回登录位（不再直接报错）
- 目标账号就是官方当前已登录账号时，不再刷新/重写登录文件，直接重启客户端即可
- refresh token 被服务端拒绝时立即把该账号标记为「需重新登录」并刷新列表状态
  （此前只在切号报错，列表里仍显示「在线」）
- **适配 WorkBuddy 5.13+ 新登录域**：5.13.1+ 改用 workbuddy.cn 登录域（旧版是 codebuddy.cn），
  两域令牌互不认可。账号池里的旧域凭证写进新登录位会先显示登录成功、约 30 秒后被客户端
  自动注销，还会因 refresh token 复用检测把池凭证一并作废（表现为「切换后 30 秒退出、两边都要重登」）
- 切换改为**登录快照优先**：每个账号在官方客户端登录期间自动留存最新登录快照（每次预检/切走时刷新），
  切回该账号时直接写回快照，不再用账号池凭证覆盖；目标账号没有快照且登录域不一致时直接拒绝并给出提示，
  不再写入必然被注销的凭证
- 切号关键步骤写入 `~/.buddybot/clientswitch/switch.log`（预检、进程停止、快照、会话克隆数量等），便于排查
- **新增「官方客户端」扫码通道**：WorkBuddy 5.13+ 官方客户端用 `www.workbuddy.cn` 登录域，
  账号池的 `codebuddy.cn` 凭证不能直接用于客户端。在【接入账号】里选【官方客户端】用该账号扫码一次，
  会单独保存一份 workbuddy.cn 域凭证（`~\.buddybot\wbcreds\<uid>.json`，不覆盖账号池凭证）
- **登录快照失效自动兜底**：官方客户端运行期间会刷新并轮换 refresh token，旧快照会失效
  （在官方客户端手动切换/登录其它账号也会撤销旧会话）。现在快照写回失败时自动改用官方客户端
  授权凭证重试一次；每次切换成功后也会立刻保存最新登录快照；都没有时直接提示去扫码授权
- 快照失效时的报错会明确提示：在账号页点【接入账号】→【官方客户端（WorkBuddy 5.13+）】重新扫码
- **按原会话同步**：切号勾选会话时，若目标账号已有同一会话的原会话（由 `~/.buddybot/clientswitch/session_links.json`
  记录会话族关系），把最新正文与元数据直接同步回原会话（保留原会话 id 与创建时间），不再新建第二个副本；
  目标账号没有该会话时才新建克隆。来回切换始终每边一个会话、内容双向同步
- **登录位为空时优先 wbcreds**：客户端自行登出后登录位被删，旧快照通常已随刷新轮换过期；
  此时切到该账号直接使用官方客户端授权凭证（wbcreds）恢复登录，不再先写旧快照触发一次 401 登出
- **停客户端后二次确认当前账号**：预检时登录位可能正处于客户端删除/重写窗口而读不到 uid，
  会把「切到当前已登录的账号」误判为换号；退出客户端后再读一次登录位，若已是目标账号则按同账号处理
  （不重写登录位、不克隆），避免旧快照 401 把账号登出
- **并发保护与切号提速**：切号流程加互斥锁（切换进行中再次点击会直接提示，不再并发改写登录位/互相回滚）；
  退出客户端改为无条件执行并短等待（不再只依赖预检结果，防止进程瞬时漏报导致客户端在克隆/写入期间自行登出）；
  会话克隆提前到改写登录位之前（克隆失败不会破坏登录位）；客户端成功重写登录位即提前判定切换成功
  （从固定等 90 秒缩短到通常 10~15 秒）；克隆过程补充 clone-start/backup/list/copy/done 阶段日志

### v1.0.20

**切号：会话勾选清单与 WorkBuddy 侧边栏对齐**

- 切号弹窗此前列出本地会话库里该账号的**所有**未删除行（实测单个账号 470 条），
  而 WorkBuddy 侧边栏只有 15 条 —— 差的 455 条是「只有元数据、没有正文」的空壳行
  （automation 跑完归档留下的残留 + 历次切号克隆出来的副本），在 WorkBuddy 里打不开
- 清单口径改为「有正文 + 未归档 + 未删除」：**470 → 15**，与侧边栏逐条对得上
- 克隆时跳过没有正文的会话，不再往目标账号堆打不开的空行（这是空壳越切越多的源头）
- 切换前提示里的会话计数口径同步对齐（原先连 `deleted_at` 都没过滤，数字虚高到上万）

**界面：托盘图标换成自己的**

- Windows 系统托盘此前用的是 Wails 默认图标，现改为项目自己的 `appicon.png`
- 直接内嵌 PNG 资源即可（Wails 的 `CreateSmallHIconFromImage` 原生支持 PNG），不必再维护一份 .ico

### v1.0.19

**切号：按勾选复制会话**

- 切号不再全量克隆会话库：切号前弹出勾选清单，只复制你勾中的会话；一个都不勾就完全不复制
- 会话库快照自动清理：切号只保留最近 3 份快照，不再每次切号都堆一份全库副本
- 新增后端接口 `ClientSwitchAPI.SwitchWithSessions` 与可克隆会话清单（`Precheck.sessions`）

**界面：全新页首工具层**

- 页首改成统一的「说明 + 操作」卡：说明在左、操作在右；需要筛选时下方接一条可换行的筛选带
- 全站替换旧的「说明条 + 右对齐悬空按钮行」两段式结构（账号管理 / Token 消耗 / 客户端消耗 / API 密钥 /
  智能体接入 / 免费额度 / 插件中心 / 技能市场 / 提效指令库 / 日志查看 / 聊天测试 / 设置）
- 白色宽侧栏 + 顶栏显示当前页面标题；控制台改为渐变主卡 + 彩色统计卡 + 趋势图
- 页面纵向节奏统一为 18px：以前每页自己写 marginBottom，漏写的就贴在一起

**修掉的实际问题**

- 日志查看页筛选条 `nowrap` + `overflow:hidden` 把「积分明细」「近 1 小时」「2xx 成功」等选项直接裁掉，
  且全局隐藏滚动条导致无法横向查看 —— 现改为可换行，所有筛选项完整可见
- 分段控件轨道底色与页面底色几乎同色（只剩一个孤立白药丸），现给轨道加描边、选中项白底主色字
- 插件中心「规则文本 / 安全命令放行白名单」改为左右两栏并排，白名单收进带边框的容器
- 「立即更新」按钮从浅紫底+呼吸光晕改为实心主色胶囊 + 上箭头图标；下载中降级为中性态
- 命令面板（Ctrl/⌘+K）补齐智能体接入 / 免费额度 / 插件中心 / 技能市场 / 提效指令库五个页面

**发行**

- 版本号提升到 1.0.19（高于官方 1.0.18），应用内「检查更新」的通道改指本仓库 `liu3055/Muxoo-Bot`：
  官方发布新版本不会覆盖这份定制发行线

---

## 功能清单

**账号池**
- 账号聚合：扫描本机凭证目录自动建池，支持扫码接入（国内/国际版）与凭证导入导出
- 状态推导：在线 / 冷却 / 过期 / 需重登 / 已禁用，全部按真实到期时间计算
- 到期优先：临期积分与 Token 自动排序提醒，优先使用临期资源

**自动化任务**
- 自动签到：每日 `/v2/billing/meter/daily-checkin` + 连登奖励档位兑换 + 抽奖次数用尽
- Token 保活：凭证临期自动刷新写回，顺带查询余额细分（已用/总量/临期作废）并刷新动态模型目录
- 猫猫旅行：领养 / 派出 / 领奖全自动状态机（global 账号无此体系如实跳过）
- 真实调度器：按配置小时触发并写任务日志，可在设置页调整策略

**OpenAI 兼容网关**
- 统一端点 `/v1/chat/completions`，SSE 流式原样中继，非流式 tool_calls 增量聚合重组
- 账号池韧性：429/5xx/401/网络/余额故障自动轮转换号；401 先换新 token 再重试
- 会话粘性：同一 `session_id` 固定同账号，复用上游 prompt 缓存降费用
- 配额与安全：按 key 的 Token/积分配额限流、模型与 IP 白名单、SHA-256 密钥鉴权
- deepseek 系自动注入 `thinking:{type:"enabled"}` + 默认推理档位

**周边能力**
- 智能体一键接入：Claude Code / Codex / OpenCode / Pi / Kimi Code / CodeBuddy 配置自动写入，支持回滚
- 统计报表：Token 消耗、成功率、P50/P90 延迟，全部真实日志聚合
- 客户端消耗：扫描本机 WorkBuddy 会话日志（`~/.workbuddy` / `~/.workbuddy-ai`），聚合客户端自身真实 token 用量（输入/输出/缓存读写、模型/项目/会话排行），与网关口径并列
- 聊天测试：内置调试台完整走鉴权/配额/路由/记账链路
- 日志查看：请求日志 + 任务日志统一检索
- 数据与备份：凭证、配置、密钥本地落盘，支持导出备份

## 界面一览

### 仪表盘

账号池与网关运行总览：在线账号、请求量、Token 消耗、账号积分余额、健康账号占比曲线、账号池状态（在线/冷却/已用/过期分布）、最近任务与系统健康，每 30 秒自动刷新。

![仪表盘](docs/screenshots/dashboard.png)

### Token 消耗

全部为网关记录的真实 usage 聚合：合计 Token、日均、请求数、会话数、成功率、平均延迟（P50/P90），支持 1/3/7/30 天时间范围切换、按输入/输出/缓存口径拆分及官方用量对照。

![Token 消耗](docs/screenshots/tokens.png)

### 客户端消耗

扫描本机 WorkBuddy 会话日志（`~/.workbuddy` / `~/.workbuddy-ai`）聚合客户端**自身**的真实 token 用量：
输入 / 输出 / 缓存读写、模型 / 项目 / 会话排行，与网关口径并列对照。

![客户端消耗](docs/screenshots/client-tokens.png)

### 账号管理

账号池核心：扫描本机凭证目录自动建池，支持扫码接入（国内/国际版）、凭证导入导出、批量签到、批量禁用；按状态（在线/冷却/过期/需重登/已禁用）筛选、到期优先排序；单账号可查看积分余额、Token 有效期、最近活动并手动刷新。

![账号管理](docs/screenshots/accounts.png)

### API 密钥

网关访问密钥管理：创建/吊销 SHA-256 密钥、按 key 配额限流（Token / 积分）、模型与 IP 白名单、用量与最近使用时间记录。

![API 密钥](docs/screenshots/keys.png)

### 聊天测试

内置的 OpenAI 兼容调试台：直连本机网关 `/v1/chat/completions`，支持模型选择（含上下文长度与本机已用提示）、System Prompt、Temperature、max_tokens、流式输出（SSE）、会话粘性、推理档位、快捷提示词，完整走鉴权 / 配额 / 账号路由 / 记账链路。

![聊天测试](docs/screenshots/chat.png)

### 智能体接入

一键把网关接入常用编程智能体客户端，自动写入各自配置文件：

| 客户端 | 写入内容 |
|---|---|
| Claude Code | `~/.claude/settings.json` 的 env（ANTHROPIC_BASE_URL / AUTH_TOKEN / 模型槽位） |
| Codex | `~/.codex/config.toml` 的 model_provider 与 `auth.json` 的 OPENAI_API_KEY |
| OpenCode | `~/.config/opencode/opencode.json` 增加 provider |
| Pi | `~/.pi/agent/models.json` 增加 providers |
| Kimi Code | `~/.kimi-code/config.toml` 的 default_model 与 providers |
| CodeBuddy / WorkBuddy | `models.json` 写入 vendor=WorkBuddy 自定义模型条目（其余模型原样保留） |

支持勾选模型槽位、按家族筛选、一键接入与回滚（undo），客户端备份可随时还原。

![智能体接入](docs/screenshots/agents.png)

### 免费额度

把 OpenCode 的免费模型摆渡进本网关：免费由价格判定、可用由探测判定，探测通过的模型会出现在
`/v1/models`、智能体接入与密钥的模型选择里；取消勾选即不再对外提供。

![免费额度](docs/screenshots/ferry.png)

### 插件中心

把 Muxoo-Bot 的能力以插件形式交给编程智能体使用（不接管、不驱动 agent，只提供数据与方法）：
MCP 工具接入、规则一源多写、安全命令自动放行、会话上下文注入、任务完成推送、提效指令安装为命令。
规则文本写进各客户端的托管块，白名单决定哪些命令免确认执行，每次写入前自动备份可回滚。

![插件中心](docs/screenshots/plugins.png)

### 技能市场

浏览与安装技能包，扩展智能体的领域能力。

![技能市场](docs/screenshots/skills.png)

### 提效指令库

常用提效指令的收藏与复制，一键写入剪贴板供日常工作复用。

![提效指令库](docs/screenshots/prompts.png)

### 日志查看

网关请求日志与定时任务日志的统一查看：按级别/时间过滤、查看单条请求的账号路由、模型、token 用量与错误详情。

![日志查看](docs/screenshots/logs.png)

### 系统设置

分组配置：通用（语言/主题）、网关服务（端口/开关）、安全与访问（REST Token）、提示词与模型、会话粘性、定时任务调度、账号池策略、数据与备份等，全部落盘本机 `config.json`。

![系统设置](docs/screenshots/settings.png)

## 网关服务

启动后在本机提供 **OpenAI 兼容** 端点（默认 `:7863`）：

```
POST http://127.0.0.1:7863/v1/chat/completions
Authorization: Bearer <在「API 密钥」创建的密钥>
```

- **流式/非流式**：SSE 原样中继；非流式支持 tool_calls 增量聚合重组
- **账号池韧性**：账号级故障（429/5xx/401/网络/余额）自动轮转换号重试；401 先用 refreshToken 换新 token（原子写回）再重试；同一 `session_id` 按会话粘性固定账号（利于上游 prompt 缓存）
- **配额与白名单**：按 key 的 Token/积分配额限流、模型与 IP 白名单
- **推理模型**：deepseek 系自动注入 `thinking:{type:"enabled"}` + 默认推理档位
- **缓存优化**：按账号隔离注入 `prompt_cache_key`（同会话稳定，复用上游前缀缓存，费用显著下降）

客户端接入示例见 [docs/OPENAI-GATEWAY-INTEGRATION.md](docs/OPENAI-GATEWAY-INTEGRATION.md)，或在「智能体接入」页一键写入。

## 定时任务

真实调度器按配置小时触发并写任务日志：

- **每日签到**：`/v2/billing/meter/daily-checkin` + 连登奖励档位兑换 + 抽奖次数用尽
- **Token 保活**：临期刷新并写回凭证；顺带查询真实余额细分（已用/总量/临期作废分桶）并刷新上游动态模型目录
- **猫猫旅行**：领养/派出/领奖状态机（global 账号无此体系，如实跳过）
- **global 账号签到日**：改领一次性 trial 加油包（幂等 14051）

## 快速开始

```bash
# 安装 Wails CLI（一次性）
go install github.com/wailsapp/wails/v3/cmd/wails3@latest

# 开发模式（热重载）
wails3 dev

# 打包
wails3 build -platform darwin/arm64    # macOS
wails3 build -platform windows/amd64   # Windows
```

纯前端预览（浏览器，仅界面无真实数据）：

```bash
cd frontend && npm install && npm run dev   # http://localhost:5173
```

浏览器预览不连接本地后端，页面会如实显示错误与空态（不会填充模拟数据）；
`wails3 dev` 或安装包运行后即为真实数据。

## 数据来源（真实实现边界）

- **账号**：扫描 `auth_dir` 下真实凭证文件（兼容嵌套/扁平两种形态），状态按真实到期时间推导
- **网关**：SHA-256 密钥鉴权、模型/IP 白名单、Token/积分配额限流、按 key 与账号真实记账
- **上游调用**：真实请求 `{realm-base}/v2/chat/completions`（官方桌面端指纹头 + SSE 流式中继，
  见 `internal/core/upstream.go`）；usage 以上游返回为准，错误按类别驱动账号冷却
- **统计**：全部由请求日志/任务日志真实聚合，无数据源的指标显示为空或「未接入」
- **模型清单**：本地种子目录 + 上游动态目录（keepalive 周期刷新，非对话模型按
  nonChatModel 口径剔除）+ 本机观测三层合并
- 界面上每个数字都必须能追到真数据：**没有 mock 回退**，浏览器环境明确报错或显示空态

## 目录结构

```
workbuddy-desktop/
├── main.go                 # Wails v3 入口（无边框窗口 + 服务注册）
├── tray.go                 # 系统托盘
├── internal/
│   ├── core/               # service / store / gateway / scheduler / accounts / stats / models
│   └── api/                # 服务绑定（Accounts/Config/Gateway/Keys/Logs/System/Stats/Models/Chat/Agents）
├── docs/                   # 网关接入文档 + 界面截图
└── frontend/
    ├── src/
    │   ├── styles/         # tokens.css（设计系统）+ app.css（组件样式）
    │   ├── components/     # layout（TitleBar/Sidebar）+ common（反馈/状态块）
    │   ├── pages/          # Dashboard / Tokens / ClientTokens / Accounts / Keys / Chat / Agents / Ferry / Plugins / Skills / Prompts / Logs / Settings
    │   ├── services/       # api.ts（IPC 桥接，零 mock）+ events.ts（后端事件订阅）
    │   ├── hooks/          # useAsync（真实错误暴露）/ useTheme
    │   └── types/          # 从 Wails 生成绑定再导出（单一类型来源）
    ├── bindings/           # wails3 generate bindings 产物（勿手改）
    └── dist/               # 构建产物（go:embed 嵌入二进制）
```

## 开发约定

- 前端只经 `services/api.ts` 访问后端；类型从 `wails3 generate bindings` 产物再导出，禁止手写镜像类型
- 颜色/间距/圆角一律使用 `tokens.css` 变量，禁止硬编码色值
- WAF 指纹脱敏、reasoning effort 降级、活跃上报（对话量刷量）为有意裁剪项：前两者待真实账号
  实测出现风控时按参考实现补齐，活跃上报涉及伪造对话量，不做；出站孤儿 tool_call 配对
  清理与残缺参数检测同属防御项，真实账号实测暴露问题再补
