# BotsTeam

轻量级本地 AI 开发团队工作台：**Go + SQLite WAL 控制面、独立 Pi Coding Agent RPC 侧车、Cocoa + WKWebView 原生 macOS 窗口**。不需要 Electron、常驻 Node 服务或用户另装 Pi。

## 核心能力

- Direct 单 Bot / Leader 委派模式，角色、模型和思考级别独立配置；模型设置通过 RPC 回读确认。
- 任务、运行、交接契约及事件持久化；停止/Pivot 对派发设屏障，终态结果与终态事件同事务落库。
- 原生窗口内的深色工作台、中英文切换、流式输出、运行光环/声波与停止后的静态状态。
- **按需自主记忆 / Skills**：Bot 自行选择相关经验检索、提炼、保存、纠错，不要求用户回答记忆问题或审批；`recorded` 可按作用域召回，但不冒充独立验证。每次检索最多 5 条、序列化 JSON ≤6144 字节，启动时不注入记忆/技能目录。详见 [记忆机制](docs/MEMORY.md)。
- 第三方原生插件采用目录指纹校验、手动启用与单次授权。Shell/插件以宿主账号执行，**不是 OS 沙箱**。
- **任务级全新上下文**：每个 Run 独立 Pi 进程、Session ID、私有配置/扩展快照。同一前端 Bot 可并行处理不同项目；相同/嵌套工作区仍串行，避免写冲突。
- **固定前缀**：系统只放固定工作合同和角色规则；项目、路径、目标、交接与项目指令快照放初始任务消息。运行中不重载系统/工具、不自动改写 `AGENTS.md` 等文件，记忆和 Skills 只通过工具进入后续上下文。
- **本地文件夹即项目**：侧栏 `+` 打开 macOS 文件夹选择器，可选择已有目录或在选择器中新建文件夹；以文件夹名建项目，同目录/别名重复打开复用原项目。文件留在原地，不上传、不复制。浏览器使用明确的本机绝对路径输入；空路径、相对路径和不存在的目录会被拒绝。已有项目及历史保留，切换时保护未保存文件，并分别保留各项目的输入草稿。

## 本机认证与数据

默认只监听 `127.0.0.1:8099`。原生本机访问 `/api/session` 可直接建立会话；浏览器写操作继续要求会话 Cookie 与 CSRF。保留 CSP，模型/记忆/技能等不可信文本使用安全 DOM 文本渲染。

App 首次发现自身旁已有 `botsteam.db` 时原地使用并记住目录，避免丢失原有项目和记忆；新安装使用 `~/Library/Application Support/BotsTeam/`。数据目录固定后不随启动工作目录变化，也不自动搬移旧库。命令行后端仍可显式指定 `-db/-data-dir/-workspace`。

Bundle ID 为 `com.chi.botsteam`，构建包含权限声明与本地 ad-hoc 签名。**这些不等于屏幕录制/辅助功能等 TCC 授权已验证**；具体系统权限须在实际插件调用中验收，未做公证分发认证。

## 构建与启动

```sh
# 构建并运行本地 App
./scripts/build-app.sh
open BotsTeam.app

# 制作标准 macOS 拖拽安装 DMG 镜像
./scripts/build-dmg.sh
# 生成根目录下的 BotsTeam.dmg（只读高压缩包，内含 BotsTeam.app 与 /Applications 替身，双击直接拖拽安装）
```

也可从终端运行原生窗口：

```sh
./BotsTeam.app/Contents/MacOS/BotsTeam
```

后端参数应传给 `BotsTeam-backend`，而不是原生窗口启动器：

```sh
./BotsTeam.app/Contents/MacOS/BotsTeam-backend \
  -addr 127.0.0.1:8099 -db /absolute/path/botsteam.db \
  -data-dir /absolute/path/private-data -workspace /absolute/path/project
```

后端还支持 `-pi`、`-agent-dir`、`-import-provider`、`-concurrency`；显式 `-open` 才在外部浏览器打开页面。默认不自动导入用户其他工具的 Provider/认证配置。

`-agent-dir` 是只读配置模板：仅拷贝 `models.json/settings.json/auth.json` 到每个 Run 的私有目录，结束后删除。不继承会话、插件、Skills 或隐式全局/项目提示词。项目根部已有 `AGENTS.md/AGENTS.override.md/SYSTEM.md/APPEND_SYSTEM.md` 会在启动时显式快照（每文件 ≤64 KiB），不热加载；更深层指令不自动发现。原生 Edit/Write 拒绝运行时修改指令文件；Shell/插件仍需单次授权，不是能阻止任意写入的 OS 沙箱。旧 `.pi/commands` 会触发 Pi 自动迁移，因此存在时拒绝启动，交由用户显式迁移。

这一分层参考了 PI-Desktop 的子代理角色合同与独立任务消息，但**不依赖 PI-Desktop 主程序或其运行时**。保证的是已测试的实际请求前缀稳定；Provider 的缓存 TTL、路由与压缩等仍会影响命中，不承诺命中率。

## 验证

```sh
# 明确测试项目内自带 Pi，而非 Homebrew Pi
BOTSTEAM_PI_PATH="$PWD/resources/pi-engine/pi" /opt/homebrew/bin/go test -count=1 -race ./...
/opt/homebrew/bin/go vet ./...
node --test scripts/web-regression.test.cjs scripts/settings-regression.test.cjs scripts/projects-regression.test.cjs
swiftc -typecheck -framework Cocoa -framework WebKit scripts/app_launcher.swift
```

Node 只用于开发期的无依赖前端回归测试，不是 App 运行依赖。真实自带 Pi 的记忆集成测试连接隔离本地模型夹具，不消耗外部模型额度。

覆盖范围和已知边界见 [交付/审查记录](docs/STATUS.md)；请勿把 RPC 开关成功、进程结束或模型自报结果当作完整工程验收。
