# Artifact Studio

[English](./README.md) | **简体中文**

单二进制 Go 守护进程、Streamable HTTP 与 stdio MCP 平台、内置 React + PixiJS 实时工作台，一站式支持按项目组织并版本化管理 **9 类产物** 的创建、预览、审查、合规检查与多格式导出。

---

## 概览

Artifact Studio 让位于任意机器上的一个或多个 AI Agent 协作操作同一个产物实例，同时你可以在本机浏览器中实时观看画布变化：

- **项目化与不可变版本**：在项目（`default` 或自定义 slug）下同时组织多种类型的产物。每次写入都会生成一个不可变版本，完整记录 Token 与 Agent 署名、文件清单、内容寻址 Blob 存储，并支持版本对比与一键回滚。
- **实时画布与跟随模式**：通过 WebSocket 实时呈现 Agent 的发布与修改。本地模式下，Agent 首次写入时可自动拉起本机浏览器；当已打开的工作台标签页开启“跟随”时，画布会自动跳转到最新写入并无刷新更新预览。
- **9 类产物 + 一等公民 Design System**：内置 `design`、`design-system`、`slides`、`whiteboard`、`docs`、`sheets`、`data`、`motion`、`page` 共 9 类产物（并支持通过 `studio types from` 导入自定义类型）。可为项目设置默认 Design System，新产物自动继承 Token、实时追踪版本过期状态，并在每次写入时校验对比度、裸色、基础 UI 与缺失资源。
- **零本地 Skill 依赖**：服务端在 MCP `initialize` 阶段直接下发规范说明、通过 `studio_quickstart` 返回写作指南与脚手架，并暴露强类型的 `studio_*` 工具集。
- **单二进制兼顾本地与远程部署**：本地默认监听 `127.0.0.1:4810`，远程可置于 TLS 反向代理（或 Docker）之后，通过独立内容源沙箱隔离产物执行。

### 支持的 9 类产物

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
| `page` | 文件 | `.artifact.json` | `html`, `png`, `pdf`, `zip` | 是 |

---

## 安装与编译

### 环境要求

- **Go** `1.27+`（见 `go.mod`）
- **Node.js 与 npm**（用于构建内置 React + PixiJS 工作台）
- **可选**：任意 Chromium 内核浏览器（通过 `CHROME_PATH` 指定，或自动发现 Chrome、Chromium、Edge、Brave、Arc、`ego lite`、Playwright Chromium），用于 `snapshot`、`taste` 以及基于浏览器的 `png`/`pdf`/`mp4`/`gif` 导出。
- **可选**：`ffmpeg`（用于 `mp4`/`gif` 动效导出），或使用 Docker（仓库内置的 `Dockerfile` 已包含 Chromium、`ffmpeg` 与中文字体）。

### 从源码构建

```bash
# 安装前端依赖
npm --prefix web ci

# 构建内嵌前端工作台并编译单二进制 -> ./bin/studio
make build
```

如需在任意终端或 MCP 客户端配置中直接调用 `studio`，可将 `./bin/studio` 放入 `PATH`（例如 `/usr/local/bin/studio`）。

运行完整验证门禁（Go vet 与 `-race` 测试、前端类型检查/单元测试/构建、单二进制冒烟测试、不变量检查以及端到端验收脚本）：

```bash
./scripts/verify.sh
```

---

## 本地模式

本地模式为默认运行模式（`--mode local`）。启动守护进程：

```bash
studio serve
```

传入 `--open` 可立即在浏览器中打开工作台；传入 `--open-browser never` 可关闭 Agent 写入时的自动开浏览器行为（本地模式默认为 `--open-browser auto`）。

首次启动时会自动完成以下初始化：

- 守护进程监听 `127.0.0.1:4810`（`--addr`），公开控制面源为 `http://127.0.0.1:4810`，隔离内容源为 `http://localhost:4810`。
- 数据存放在 `~/.artifact-studio`（可通过 `--home` 或 `STUDIO_HOME` 覆盖）。
- 自动生成名为 `local` 的引导 `admin` Token，并以 `0600` 权限写入 `~/.artifact-studio/token`。
- 运行时元信息（`url`、`contentUrl`、`addr`、`pid`、`mode`、`version`）写入 `~/.artifact-studio/daemon.json`（该文件绝不包含 Token）。

### 登录工作台

生成并打开 120 秒有效的一次性浏览器登录链接：

```bash
studio login
# 仅打印链接，不自动打开浏览器：
studio login --no-open --next /
```

也可以直接访问 `http://127.0.0.1:4810/login`，粘贴 `~/.artifact-studio/token` 中的内容登录。

### 自动拉起与优雅停止

在不指定 `--server` 的情况下运行本地 CLI 命令或 `studio mcp` 时，客户端会读取 `<home>/daemon.json` 连接已运行的守护进程；若尚未运行，则自动以 `--idle-timeout 30m` 拉起本地守护进程，在无 HTTP/WS 流量且无工作台标签页连接满 30 分钟后自动退出。

随时可通过以下命令优雅停止守护进程：

```bash
studio stop
```

---

## 远程模式

远程模式将一台共享 Artifact Studio 实例托管在服务器上，供多台机器上的 Agent 协作访问。它要求在保留原始 `Host` 请求头的 TLS 反向代理（如 Caddy 或 Nginx）后配置**两个独立源**：

- `--public-url`（或 `STUDIO_PUBLIC_URL`）：托管工作台 SPA、`/api/*`、`/ws`、`/mcp`、`/auth/login` 与带签名的 `/dl/*` 下载。
- `--content-url`（或 `STUDIO_CONTENT_URL`）：在 `/c/{cap}/{id}/v{n}/*` 下以无 Cookie 只读沙箱方式提供产物文件。

```bash
studio serve \
  --mode remote \
  --addr 127.0.0.1:4810 \
  --home /var/lib/artifact-studio \
  --public-url https://studio.example.com \
  --content-url https://content.example.com
```

远程模式首次启动时会在 `<home>/token`（权限 `0600`）中生成名为 `admin` 的引导管理员 Token。请为每台机器或每个 Agent 客户端签发独立的 `agent` 角色 Token，以便版本历史清晰署名：

```bash
ADMIN_TOKEN=$(cat /var/lib/artifact-studio/token)

studio --server https://studio.example.com --token "$ADMIN_TOKEN" \
  token create laptop/claude-code --role agent --json

studio --server https://studio.example.com --token "$ADMIN_TOKEN" \
  token create desktop/codex --role agent --json
```

也可以使用内置的多阶段 `Dockerfile` 容器化部署（镜像内含 Chromium、`ffmpeg` 和 CJK 字体）。完整的反向代理（Caddy 示例）、Docker 运行参数、垃圾回收与网络安全建议请参阅 [docs/deploy/remote.md](./docs/deploy/remote.md)。

---

## 连接 Agent

本地与远程客户端均通过 Bearer Token 鉴权。CLI 与 stdio 薄客户端按以下优先级解析 Token：

1. `--token <value>`
2. `STUDIO_TOKEN` 环境变量
3. `--token-file <path>`
4. `<home>/token`（仅本地模式，未指定 `--server` 时）

本地守护进程使用 `http://127.0.0.1:4810/mcp`，远程部署使用 `https://studio.example.com/mcp`。

### 方式 A：Streamable HTTP MCP（推荐）

支持 Streamable HTTP 的客户端可直接连接 `/mcp` 并附带 `Authorization: Bearer ...` 请求头。产物内容随 MCP 工具调用内联传输（大文件或二进制经 `studio_upload` 上传），Agent 所在机器无需安装本地二进制，也无需共享磁盘。

#### Claude Code

```bash
export STUDIO_TOKEN="ast_your_agent_token"

claude mcp add --transport http artifact-studio https://studio.example.com/mcp \
  --header "Authorization: Bearer $STUDIO_TOKEN"
```

#### Codex（`~/.codex/config.toml`）

```toml
[mcp_servers.artifact-studio]
url = "https://studio.example.com/mcp"
bearer_token_env_var = "STUDIO_TOKEN"
```

#### Antigravity（`mcp_config.json`）

```json
{
  "mcpServers": {
    "artifact-studio": {
      "serverUrl": "https://studio.example.com/mcp",
      "headers": {
        "Authorization": "Bearer ast_your_agent_token"
      }
    }
  }
}
```

#### 通用 Streamable HTTP MCP 客户端

```json
{
  "mcpServers": {
    "artifact-studio": {
      "type": "http",
      "url": "https://studio.example.com/mcp",
      "headers": {
        "Authorization": "Bearer ast_your_agent_token"
      }
    }
  }
}
```

### 方式 B：stdio 薄客户端（`studio mcp`）

面向仅支持 stdio 的 MCP 宿主，或当你希望使用本机 `files[].local_path` 上传、`save_to` 导出到本地磁盘以及远程写入时在本机自动打开浏览器，可运行 stdio 薄客户端：

```bash
studio mcp [--server URL] [--token-file PATH] [--agent NAME] [--prefer-embedded]
```

**通过 stdio 薄客户端连接远程服务器：**

```json
{
  "mcpServers": {
    "artifact-studio": {
      "command": "studio",
      "args": [
        "mcp",
        "--server", "https://studio.example.com",
        "--token-file", "/path/to/agent.token",
        "--agent", "my-agent/1.0"
      ]
    }
  }
}
```

**通过 stdio 薄客户端连接本地守护进程**（未运行时自动以 `--idle-timeout 30m` 拉起）：

```json
{
  "mcpServers": {
    "artifact-studio": {
      "command": "studio",
      "args": ["mcp"]
    }
  }
}
```

`studio mcp` 绝不会在本地打开 `studio.db`。它向 `{server}/mcp` 代理工具发现与调用，将 `local_path` 流式上传到 `POST /api/blobs`，通过签名链接把 `save_to` 导出保存到本地，透传宿主的 `clientInfo`（或 `--agent`）用于版本署名，并在服务端返回 `presented.mode = "none"` 且未设置 `--prefer-embedded` 时在本机自动打开一次 `loginUrl`。

---

## `studio_*` MCP 工作流

Agent 初始化 MCP 会话时，服务端会通过 `initialize.result.instructions` 下发权威使用说明，并暴露 18 个强类型 `studio_*` 工具——无需在本地维护 Skill 文件。

### 标准创作闭环

1. **获取规范与模板（`studio_quickstart`）**：携带 `type`（或自然语言 `intent`）与 `project` 调用 `studio_quickstart`，返回该类型的 Markdown 写作指南、可通过校验的起始文件以及项目默认 Design System（`cssVariables` 与 `DESIGN.md`）。
2. **创建或发布版本（`studio_publish`）**：使用 `studio_publish(project, type, title, files)` 创建新产物——若项目配置了默认 Design System 且该类型支持 DS，则会在 `v1` 自动安装。更新已有产物时调用 `studio_publish(artifact_id, base_version, files, delete, replace_all)`。
3. **精准文本编辑（`studio_edit`）**：携带 `base_version` 对 UTF-8 文件执行原子化的 `old_string` → `new_string` 替换。
4. **乐观锁与冲突处理（`base_version`）**：每次更新都应携带最近一次读取或写入得到的 `base_version`。若其他 Agent 或工作台已抢先写入，服务端会返回 `version_conflict` 及 `details.currentVersion`；调用 `studio_read` 合并变更后再以最新 `base_version` 重试。
5. **修复检查诊断（`studio_check`）**：每次写入都会针对刚提交的版本运行确定性合规检查，并返回 `diagnostics`；在交付用户前修复所有 error 级诊断。
6. **历史查看与回滚（`studio_history`、`studio_rollback`）**：使用 `studio_history` 查看带署名的版本记录与文件级差异，使用 `studio_rollback(artifact_id, to_version)` 将任意历史版本恢复为新的不可变 HEAD 版本（记录 `restoredFrom`）。
7. **二进制资源与导出（`studio_upload`、`studio_snapshot`、`studio_export`）**：大文件或二进制资源先经 `studio_upload` 上传并在 `studio_publish` 中以 `{path, blob}` 引用；使用 `studio_snapshot` 截取渲染 PNG，或使用 `studio_export` 导出 `pptx`/`docx`/`xlsx`/`pdf`/`html`/`mp4` 等成品。

### MCP 工具一览

| 工具 | 用途 |
| :--- | :--- |
| `studio_quickstart` | 按 `intent` 推荐产物类型，并返回写作指南、起始文件与项目 Design System |
| `studio_publish` | 创建新产物，或基于 `base_version` 提交内联 `files`、`blob` 引用及 `delete` 形成新版本 |
| `studio_edit` | 携带 `base_version` 对文本文件执行原子搜索替换（`old_string` → `new_string`） |
| `studio_read` | 读取 HEAD 或指定 `version` 的产物元数据、文件清单、DS 状态或文件内容 |
| `studio_list` | 按 `project`、`type`、`query` 或 `include_deleted` 筛选产物 |
| `studio_history` | 列出不可变版本历史，并可选计算两版之间的文件级差异（`from_version`、`to_version`） |
| `studio_rollback` | 将历史版本 `to_version` 恢复为新的不可变 HEAD 版本 |
| `studio_delete` | 软删除产物（可在工作台或通过 REST `restore` 接口恢复） |
| `studio_open` | 导航跟随中的工作台标签页到指定产物/项目（或返回 `viewUrl` / `loginUrl`） |
| `studio_check` | 对 HEAD 或历史 `version` 运行确定性合规检查 |
| `studio_snapshot` | 通过无头 Chromium 渲染产物 PNG 预览（返回内联图片与 `downloadUrl`） |
| `studio_export` | 导出 `png`、`pdf`、`html`、`figma-html`、`zip`、`pptx`、`docx`、`md`、`xlsx`、`csv`、`json`、`svg`、`mp4`、`gif`、`css`、`design-md` |
| `studio_upload` | 将原始字节（`content_base64`，或通过 `studio mcp` 传 `local_path`）写入内容寻址 Blob 存储 |
| `studio_data` | 对 JSON 后端产物执行结构化数据操作（`get`、`list`、`set`、`patch`、`delete`、`batch`） |
| `studio_comments` | 管理带锚点的评审批注（`list`、`add`、`reply`、`resolve`、`pending`） |
| `studio_project` | 列出、创建或更新项目（支持设置或清除项目默认 `design_system_id`） |
| `studio_design_system` | 查询 DS 状态（`status`）、生成 CSS/`DESIGN.md`（`generate`）、安装/同步 DS（`install`）或从网页提取 Token（`taste`） |
| `studio_share` | 为产物的最新（HEAD）版本创建、列出或撤销分享链接（`create`、`list`、`revoke`）；`kind` 可选人类查看页面或 agent 拉取清单 |

---

## CLI 参考

所有 CLI 命令均通过 HTTP API 与守护进程通信（仅 `types` 与 `skill` 在本地执行），绝不直接打开 `studio.db`。

### 全局参数与环境变量

| 参数 | 环境变量 | 说明 |
| :--- | :--- | :--- |
| `--home <dir>` | `STUDIO_HOME` | Studio 数据目录（默认 `~/.artifact-studio`） |
| `--addr <host:port>` | — | 本地守护进程监听/目标地址（默认 `127.0.0.1:4810`，`serve --mode remote` 默认 `0.0.0.0:4810`） |
| `--server <url>` | — | 守护进程基础 URL（覆盖 `--addr`；连接远程服务器时使用） |
| `--token <token>` | `STUDIO_TOKEN` | 鉴权使用的 Bearer Token |
| `--token-file <path>` | — | 存放 Bearer Token 的文件路径 |
| `--json` | — | 输出机器可读的 JSON |

其他环境变量：`STUDIO_PUBLIC_URL` 与 `STUDIO_CONTENT_URL`（分别作为 `studio serve --public-url` 与 `--content-url` 的回退值）、`STUDIO_OPENER`（自定义浏览器打开程序）、`CHROME_PATH`（显式指定 Chromium 可执行文件路径）。

### 常用子命令

```bash
# 守护进程与 MCP 桥接
studio serve [--mode local|remote] [--addr HOST:PORT] [--open] [--open-browser auto|never] \
             [--public-url URL] [--content-url URL] [--idle-timeout 30m] \
             [--max-blob-bytes N] [--max-request-bytes N]
studio mcp   [--server URL] [--token-file PATH] [--agent NAME] [--prefer-embedded]
studio gc    [--purge-after 30d] [--blob-grace 24h] [--json]
studio stop  [--json]

# 登录与 Token 管理
studio login [--no-open] [--next /] [--json]
studio token create <name> [--role agent|admin] [--json]
studio token list [--include-revoked] [--json]
studio token revoke <name> [--json]

# 项目管理
studio project list [--json]
studio project create [<name>] [--name NAME] [--slug SLUG] [--description TEXT] [--ds DS_ID] [--json]

# 产物发布与版本管理
studio create <type> [--title TITLE] [--project SLUG] [--ds DS_ID] [--json]
studio publish [<id>] --dir <path> [--type TYPE] [--title TITLE] [--project SLUG] \
               [--ds DS_ID] [--base-version N] [--replace-all] [--message MSG] \
               [--no-check] [--prefer-embedded] [--json]
studio list [--project SLUG] [--type TYPE] [--query TEXT] [--include-deleted] [--limit N] [--json]
studio open <id> [--prefer-embedded] [--json]
studio check <id> [--version N] [--json]
studio history <id> [--limit N] [--before N] [--from A --to B] [--json]
studio rollback <id> <version> [--base-version N] [--message MSG] [--json]
studio share create <id> [--kind view|agent] [--expires-in-hours N] [--label TEXT] [--json]
studio share list <id> [--json]
studio share revoke <id> <shareId> [--json]

# Design System、截图与导出
studio ds generate <ds-id> [--json]
studio ds install <ds-id> <target-id> [--json]
studio taste <url> [--apply <ds-id>] [--out FILE] [--json]
studio snapshot <id> [--path REL] [--width W] [--height H] [--theme light|dark] [--out FILE] [--json]
studio export <id> --format <fmt> [--out FILE] [--width W] [--height H] [--theme light|dark] \
              [--landscape] [--fps N] [--duration SEC] [--sheet-name NAME] [--json]

# 结构化数据、评审批注、自定义类型与 Skill
studio data get|list|set|patch|delete <id> ...
studio comments list|add|reply|resolve|pending ...
studio types list [--json]
studio types from <html-path> --id <kebab-id> [--name NAME] [--json]
studio skill install [--target claude|codex|cursor|all] [--dir PATH] [--json]
studio version
```

---

## 工作台导览

- **项目列表与动态（`/`）**：浏览所有项目及产物数量，新建项目，并在右侧实时查看 `Recent Activity` 动态流。
- **项目产物视图（`/p/{slug}`）**：按类型筛选或按标题搜索项目内产物，在项目内新建产物，并可切换显示已软删除的产物以一键恢复。
- **实时画布（`/a/{id}`）**：预览与编辑全部 9 类产物。顶栏展示项目面包屑、版本徽标（`v{n} · token · agent · 相对时间`），在安装 Design System 时还会显示 DS 状态徽标，过期时支持一键同步到最新 DS 版本。
- **跟随 Agent 模式**：全局顶栏提供“跟随”开关（默认开启，记忆在 `localStorage` 中），使当前标签页自动跟随各项目中的最新 Agent 写入。若新版本落在当前产物上，仅刷新沙箱预览 iframe URL，不会整页重载。关闭开关即可固定停留在当前产物。
- **版本历史、对比与回滚（`?panel=history`）**：打开历史抽屉查看每次提交的类型、消息、Token、Agent 署名与增删改统计（同一作者 5 分钟内的连续提交自动折叠为可展开分组）。点击任意版本可只读预览（`?v=N`），勾选任意两个版本可查看并排或统一行级文本差异（`?panel=history&from=A&to=B`），并可通过页内确认框安全回滚到历史版本。

---

## 分享链接（Sharing）

已鉴权用户（`admin` 或 `agent` 角色）可以通过工作台顶栏的 **Share** 按钮、CLI（`studio share create <id> [--expires-in-hours N] [--label s]`）、REST API（`POST /api/artifacts/{id}/shares`）或 `studio_share` MCP 工具，为任意产物生成只读分享链接。

- **免登录只读访问**：拿到 `<public-origin>/s/<token>` 链接的任何人都可以无需登录直接只读查看产物（不依赖也不设置 Cookie）。白板支持平移、缩放与适配视口但禁止修改；文档支持切换标签页只读浏览；带 HTML 入口的类型（`page`、`design`、`slides`、`motion`、`design-system`）通过沙箱化的内容源 iframe 渲染预览。
- **仅展示最新（HEAD）版本**：分享链接始终指向产物的当前最新版本并自动轮询刷新，绝不暴露历史版本、评审批注、项目元数据或认证 Token。
- **Agent 拉取链接**：`studio share create <id> --kind agent`（或 `studio_share` 中的 `kind="agent"`、Share 弹窗中的 "Agent pull link" 类型）会返回 `<public-origin>/api/share/<token>/pull` —— 一个面向其他 agent 的 curl 友好 JSON 清单，无需 Studio Token。`GET /api/share/<token>/pull` 列出全部文件（路径、大小、sha256、内容类型、下载 URL）以及 zip / 导出链接和可直接复制的使用说明；`GET /api/share/<token>/pull/files/<path>` 下载单个文件；`GET /api/share/<token>/pull/archive` 将全部文件打包为 zip 流式下载；`GET /api/share/<token>/pull/export/<format>` 渲染导出产物（如 `md`）。所有端点始终跟随 HEAD 版本，重新获取清单即可拿到最新内容。撤销与过期规则与查看链接完全一致。
- **随时撤销与过期控制**：分享 Token 为 32 字节随机值，数据库仅保存其 SHA-256 哈希，明文 URL 仅在创建时展示一次。可设置 1–8760 小时有效期，也可随时通过 Share 弹窗、`studio share revoke <id> <shareId>`、`DELETE /api/artifacts/{id}/shares/{shareId}` 或 `studio_share(action="revoke")` 立即撤销；软删除产物也会使该产物的分享链接失效。

---

## 安全模型

- **Token 与角色**：Token 采用 `ast_` 前缀与 32 字节随机数，数据库仅保存其 SHA-256 哈希。`admin` 角色可管理 Token 及调用管理接口（`/api/tokens`、`/api/admin/gc`、`/api/admin/shutdown`）；`agent` 角色可读写项目、产物与评审批注，但无法管理 Token 或执行管理员操作。
- **浏览器会话**：支持 120 秒单次有效的登录链接（`/auth/login?code=...`）或 `/login` 页手动粘贴 Token 登录。会话在数据库中仅存哈希，Cookie 带 `HttpOnly`、`SameSite=Strict` 属性，当 `--public-url` 为 HTTPS 时自动使用 `__Host-as_session` 与 `Secure`。
- **Origin 与 Host 校验**：所有携带非公开源 `Origin`（含 `Origin: null`）的请求均返回 HTTP `403`；基于 Cookie 的写请求必须携带匹配的 `Origin`。未知 `Host` 一律返回 HTTP `421 Misdirected Request` 以防御 DNS rebinding（仅 `GET /healthz` 允许任意 `Host`）。
- **内容源隔离**：产物字节仅从独立内容源的不可变签名路径（`/c/{cap}/{id}/v{n}/{path}`）提供，强制附带 `Content-Security-Policy: sandbox allow-scripts allow-forms allow-modals allow-popups allow-downloads; frame-ancestors <publicOrigin>`（不含 `allow-same-origin`）、`X-Content-Type-Options: nosniff` 与 `Referrer-Policy: no-referrer`。内容路由不读 Cookie、不挂载任何 API/MCP/WS 路由，产物脚本运行在不透明源中，无法访问工作台 DOM 或控制面接口。Design 原型跳转与 Motion 时间轴通过受限的 `postMessage` 桥接脚本（`/__studio/bridge.js`）通信。

---

## 数据目录结构（`--home`）

所有持久化状态统一存放在 `--home`（默认 `~/.artifact-studio`）下：

```text
~/.artifact-studio/
├── studio.db                     # SQLite 数据库（WAL，schema v2）— 仅由守护进程打开
├── daemon.lock                   # 排他文件锁，防止同目录多进程并发冲突
├── daemon.json                   # 运行时 URL、addr、pid、mode、version（绝不含 Token）
├── token                         # 引导管理员 Token（权限 0600）
├── content.key                   # /c/* 与 /dl/* 签名用 32 字节 HMAC 密钥（权限 0600）
├── blobs/sha256/<ab>/<64hex>     # 只读（0444）内容寻址不可变文件块
├── artifacts/<id>/               # 每个产物 HEAD 版本的物化工作树
├── exports/<id>/                 # 非版本化导出缓存
├── backups/                      # 迁移前自动生成的 SQLite 备份（VACUUM INTO）
├── migrations/
│   ├── v2-report.json            # v1 -> v2 迁移报告（计数、跳过符号链接、缺失目录、错误明细）
│   └── v2-quarantine/<id>/       # 迁移时逐字节隔离保留的未导入文件
└── custom-types/                 # 导入的自定义产物类型定义
```

---

## 从 v1 升级

升级已有 v1 `--home` 目录全自动完成：

1. **迁移前备份**：v2 守护进程检测到 v1 数据库时，会先通过 `VACUUM INTO` 生成一致性备份 `<home>/backups/studio-v1-<时间戳>.db`。
2. **事务化升级**：在单个 SQLite 事务内创建 v2 数据表、插入默认项目 `default`、将已有产物文件哈希入库至 `blobs/sha256/`、为每个产物生成 `v1`（`kind: "migrate"`）、将旧评审批注迁入 `v1`，并将 schema 升级为 `user_version = 2`。
3. **工作树零拷贝保留**：原位于 `<home>/artifacts/<id>/` 下的产物原地保留零拷贝；来自外部路径的旧产物则物化到 `<home>/artifacts/<id>/`，且不改动原目录。
4. **安全隔离（绝不静默删除）**：v1 崩溃残留的临时文件（如 `.studio-write-*`、`.studio-tmp-*`）、不合法路径（控制字符、反斜杠、顶层 `.studio*`）以及大小写/NFC 冲突路径，都会在**事务提交前**逐字节复制并 `fsync` 到 `<home>/migrations/v2-quarantine/<artifactId>/`，并在 `<home>/migrations/v2-report.json` 中完整记录。
5. **故障恢复**：迁移任一步失败时事务自动回滚，`studio.db` 保持 v1 原样。不支持从 v2 自动降级回 v1，如需回退请直接使用 `<home>/backups/` 中的备份文件恢复。

---

## 故障排查

- **`421 Misdirected Request`**：请求的 `Host` 头与 `--public-url` 或 `--content-url` 不匹配。请确认反向代理完整保留原始 `Host` 头；本地模式下请通过 `http://127.0.0.1:4810` 访问工作台（`http://localhost:4810` 专供隔离内容源使用）。
- **`401 Unauthorized` 或 `403 Forbidden`**：确认 Token 有效且未被吊销（`studio token list`），并已通过 `--token`、`STUDIO_TOKEN`、`--token-file` 或 `Authorization: Bearer ...` 正确传递。注意 `agent` 角色 Token 无法调用管理接口（`token`、`gc`、`stop`），且来自第三方或 `null` Origin 的浏览器请求会被主动拦截。
- **`409 version_conflict`**：其他写入已使产物版本超过你传入的 `base_version`。先调用 `studio_read`（或 `studio history <id>`）获取 `details.currentVersion`，合并修改后用最新 `base_version` 重试。
- **截图或 `png`/`pdf`/`mp4` 导出无法启动浏览器**：通过 `CHROME_PATH` 指定本机 Chromium/Chrome 可执行文件路径，或直接使用仓库内置的 `Dockerfile`（已打包 Chromium、`ffmpeg` 与中文字体）。
- **守护进程拒绝启动（`daemon.lock` 被占用）**：已有另一个守护进程占用了同一 `--home` 目录。请先运行 `studio stop` 停止它，或通过 `--home <dir>` 指定独立目录。
- **产物内无法使用 `localStorage` / `sessionStorage`**：产物预览刻意运行在不含 `allow-same-origin` 的不透明源 CSP 沙箱中，以隔离不可信代码与控制面。当 `page` 清单声明 `local-storage` 能力时，`studio check` 会给出 `page.local_storage` 警告。

---

## 开发与致谢

```bash
make test      # 运行 Go -race 测试与 Vitest 前端单元测试
make build     # 构建内置前端并编译单二进制
make verify    # 执行 ./scripts/verify.sh 完整验证与验收门禁
```

致谢与第三方依赖许可说明请参阅 [THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md)。
