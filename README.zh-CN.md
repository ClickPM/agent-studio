# Agent Studio

[English](./README.md) | **简体中文**

单二进制 Go 守护进程、stdio MCP 服务器与内置 React + PixiJS 本地工作台，一站式支持 **9 类产物的创建、预览、审查、合规检查与多格式导出**。

---

## 核心特性

- **单二进制部署，零外部运行时依赖**：Go HTTP/WebSocket 守护进程 + SQLite 索引（`modernc.org/sqlite`）+ 内嵌生产级前端工作台（`React 19`、`PixiJS 8`、`TipTap`、`ECharts`、`Tailwind CSS 4`）。
- **内置 9 种产物类型**，并支持导入自定义 HTML 类型（`studio types from`）。
- **字节级无损 `.dc.html` 组件**：仅对目标 UTF-8 字节区间打补丁，绝不破坏无关标签、注释或格式。
- **一等公民 Design System 工作流**：编辑 `tokens.json` 后通过 `studio ds generate` / `studio ds install` 一键生成并安装，配合 `studio check` 执行 WCAG 对比度、裸色 Token 合规、基础 UI 规则与本地资源缺失检查。
- **真实多格式导出与无头渲染**：支持导出 `html`、`figma-html`、`png`、`pdf`、`svg`、`pptx`、`docx`、`md`、`xlsx`、`csv`、`mp4`、`gif`、`css`、`json`、`zip`。自动发现本机 Chrome、Chromium、Edge、Brave、Arc、`ego lite` 与 Playwright Chromium（也支持通过 `CHROME_PATH` 指定）。
- **原生面向 Agent 的 MCP 与 CLI**：通过 stdio 暴露 3 个统一 MCP 工具（`Artifact`、`ArtifactData`、`ArtifactComments`），支持 `--home` 守护进程严格隔离，并可一键将内置 Skill 安装到 Claude、Codex 与 Cursor。

---

## 支持的 9 类产物

| 类型 | 存储模式 | 标识文件 | 支持导出格式 | 支持 Design System |
| :--- | :--- | :--- | :--- | :---: |
| `design` | 文件 | `project/canvas.json` | `png`, `pdf`, `html`, `figma-html`, `zip` | 是 |
| `design-system` | 文件 | `project/design-system.json` | `css`, `design-md`, `json`, `zip` | — |
| `slides` | 文件 | `project/deck.json` | `pdf`, `pptx`, `html`, `png`, `zip` | 是 |
| `whiteboard` | JSON | `db/board/meta.json` | `svg`, `png`, `zip` | — |
| `docs` | JSON | `doc/doc.json` | `md`, `html`, `docx`, `pdf`, `zip` | — |
| `sheets` | JSON | `sheet/sheet.json` | `xlsx`, `csv`, `zip` | — |
| `data` | JSON | `db/dash/meta.json` | `json`, `html`, `pdf`, `zip` | 是 |
| `motion` | JSON | `db/film/meta.json` | `mp4`, `gif`, `html`, `zip` | 是 |
| `page` | 文件 | `.artifact.json` | `html`, `zip` | — |

---

## 快速开始

### 环境要求

- **Go**（1.27+，见 `go.mod`）
- **Node.js 与 npm**（用于构建内置 Web 工作台）
- 可选：本机任意 Chromium 内核浏览器（自动发现或通过 `CHROME_PATH` 指定），用于 `snapshot`、`taste` 以及基于浏览器的 `png`/`pdf`/`mp4`/`gif` 导出。

### 编译构建

```bash
# 首次安装前端依赖
npm --prefix web install

# 构建内嵌前端并编译单二进制 -> ./bin/studio
make build
```

或者直接运行完整验证门禁（Go vet 与 `-race` 测试、前端类型检查/单测/构建、单二进制编译、E2E 冒烟测试及规则检查）：

```bash
./scripts/verify.sh
```

### 启动本地工作台

```bash
./bin/studio serve --open
```

守护进程默认监听 `127.0.0.1:4810`，数据目录为 `~/.agent-studio`（可通过 `--home` / `STUDIO_HOME` 与 `--addr` 自定义）。

---

## CLI 常用命令

所有命令均支持 `--json` 输出结构化 JSON、`--home <dir>` 隔离工作目录、`--addr <host:port>` 指定守护进程地址。

```bash
# 1. 创建 Design System，修改 tokens.json 后重新生成 tokens.css / DESIGN.md / manifest.json
./bin/studio create design-system --title "Brand System" --json
./bin/studio ds generate <ds-id> --json

# 2. 创建 Design 产物并关联 Design System
./bin/studio create design --title "Landing Page" --ds <ds-id> --json
# 或安装到已有产物
./bin/studio ds install <ds-id> <artifact-id> --json

# 3. 执行确定性合规检查（DC 语法、WCAG 对比度、Token 裸色检查、基础 UI 规则、缺失本地资源）
./bin/studio check <artifact-id> --json

# 4. 导出独立可交互 HTML、Figma 扁平 HTML、PNG 截图以及 PPTX / DOCX / XLSX / SVG 等
./bin/studio export <artifact-id> --format html --out ./out.html
./bin/studio export <artifact-id> --format figma-html --out ./figma.html
./bin/studio snapshot <artifact-id> --out ./preview.png

# 5. 从线上页面提取视觉风格 Token，并可选直接应用到 Design System
./bin/studio taste https://example.com --apply <ds-id> --json

# 6. 结构化数据读写与评审批注队列
./bin/studio data --help
./bin/studio comments --help

# 7. 将内置 Agent Skill 安装到 Claude / Codex / Cursor
./bin/studio skill install --target all
```

---

## MCP 服务器（stdio）

以 stdio 模式启动 MCP 服务器：

```bash
./bin/studio mcp
```

MCP 客户端配置示例：

```json
{
  "mcpServers": {
    "agent-studio": {
      "command": "/path/to/agent-studio/bin/studio",
      "args": ["mcp"]
    }
  }
}
```

暴露的 3 个统一 MCP 工具：

- **`Artifact`**：`quickstart`、`create`、`list`、`get`、`open`、`check`、`snapshot`、`export`、`install_ds`、`taste`、`delete`
- **`ArtifactData`**：沙箱限定路径下的产物 JSON 数据读写
- **`ArtifactComments`**：带画板/坐标锚点的评审批注、回复与解决队列

---

## 项目架构

```text
cmd/studio/            CLI 入口（Cobra 子命令与 stdio MCP 启动）
internal/
  browser/             无 panic 的 go-rod Chromium 控制器（截图、PDF、Taste 提取与浏览器发现）
  conformance/         确定性质量门禁（DC 语法、WCAG AA 对比度、裸色检查、基础 UI、缺失资源）
  daemon/              HTTP/WebSocket 守护进程、/files 静态服务与内置 Web UI 托管
  dc/                  .dc.html 组件的字节区间解析器与无损补丁引擎
  exporters/           原生导出器（HTML、Figma HTML、SVG、PPTX、DOCX、XLSX、Markdown、PDF、PNG、MP4/GIF、ZIP）
  mcp/                 stdio MCP 服务与按 --home 严格隔离的守护进程发现
  registry/            9 类内置产物规范、脚手架生成与自定义类型加载
  store/               SQLite 产物/批注索引与事务型 Design System 生成/安装器
  types/               共享领域模型定义
  webui/               通过 go:embed 嵌入 web/dist
web/
  src/                 React 19 工作台外壳与 9 类产物编辑器
  packages/
    canvas-engine/     PixiJS 8 + rbush 空间索引画布引擎
    dc-runtime/        .dc.html 独立浏览器运行时（插值与 data-goto 视图切换）
skills/studio/         内置规范 Agent Skill（SKILL.md）
scripts/verify.sh      全量本地与 CI 自动化验证及 E2E 冒烟脚本
```

---

## 开发与验证

```bash
make test      # 运行 Go race 测试与 Vitest 前端单元测试
make build     # 构建前端并编译单二进制
make verify    # 执行 ./scripts/verify.sh 完整验证门禁
```

---

## 致谢与许可

关于致谢与第三方依赖许可说明，请查看 [THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md)。
