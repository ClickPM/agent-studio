# Artifact Studio Platform v2 设计

状态：已定稿，按第 15 节切片实施。基线 commit `ccdb577`。
约定：HTTP JSON 字段一律 camelCase（沿用现有 API）；MCP 工具参数一律 snake_case（对标 Claude Artifacts）；MCP 结果沿用 HTTP 的 camelCase 结构。

## 0. 目标与非目标

目标（对应产品硬约束）：

1. 单人使用的 agent artifact 平台：任意机器上的任意 agent 都能对同一个实例创建、修改产物。
2. 远程写入：内容随请求传输，不再要求 agent 与 daemon 共享磁盘。
3. project → 多个不同类型产物；每次修改是不可变版本，记录修改者与署名 agent，可回滚。
4. agent 开始调用时，用户本机浏览器里出现画布并实时刷新。
5. 写入语义、数据模型、使用说明对标 Claude Artifacts，使用说明随服务下发，不依赖本地 skill。
6. 同一个二进制支持本地部署与远程部署；AS 是完整设计系统平台（9 类产物 + DS + 校验 + 导出）。

非目标（本轮）：多用户与权限分级（仅 admin / agent 两种 token 角色）、编辑器功能扩展、实时协同编辑（CRDT）、行级文本 diff 之外的富 diff、对象存储后端。

## 1. 现状差距（已复核 `ccdb577`）

| # | 差距 | 位置 |
|---|------|------|
| G1 | HTTP API 无鉴权，仅 WS 校验 Origin | `internal/daemon/server.go:252-301`、`internal/daemon/http_helpers.go:84-100` |
| G2 | 产物文件 `/files/{id}/*` 与 `/api/*`、工作台同源，无 CSP；产物 JS 可调 API 改删其他产物 | `internal/daemon/server.go:267`、`files.go:97-124` |
| G3 | MCP 仅 stdio；create 返回本机 `rootDir` 让 agent 直写磁盘；MCP 进程直开 `studio.db`，daemon 不可达时本地兜底创建；无"带内容发布" | `internal/mcp/server.go:88,129`、`artifact.go:132-206` |
| G4 | 只有 `artifacts`、`comments` 两张表，无 project / version / owner | `internal/store/store.go:88-124` |
| G5 | `putFile` 等写入无版本/ETag，并发静默覆盖 | `internal/daemon/files.go:66-95` |
| G6 | 使用说明依赖 `studio skill install`，SKILL.md 仅 3 行 | `skills/studio/SKILL.md` |
| G7 | 对比度/原始色值/baseline 检查只覆盖 design、slides；page 只校验 `.artifact.json` | `internal/conformance/conformance.go:36-76` |
| G8 | CLI 命令经 `ensureDaemon` 拉起常驻 daemon，结束后不退出 | `internal/mcp/daemon.go:92-158` |
| G9 | 编辑器依赖同源 iframe（`contentDocument` / `contentWindow` 直接访问）：Design 原型模式、Motion 时间轴 | `web/src/editors/design/DesignEditor.tsx:233-256`、`web/src/editors/motion/MotionEditor.tsx:126-140` |
| G10 | 多处写入绕过任何统一路径：`patchDC`、`setData`、`importCSV`、DS generate/install、taste apply 各自直写磁盘 | `internal/daemon/api.go`、`browser_actions.go` |

## 2. 架构总览

```
 agents (任意机器)                                   用户浏览器
 ┌──────────────┐  Streamable HTTP MCP  ┌──────────────────────────────────────────┐
 │ Claude Code  │──── /mcp (Bearer) ───▶│ app router  (public origin)              │
 │ Codex / pi … │                       │  /api/* (Bearer 或 session cookie)       │◀── 工作台 SPA + WS
 └──────────────┘                       │  /mcp    /ws    /auth/login  /dl/{cap}   │
 ┌──────────────┐  stdio                │                                          │
 │ agent + 本机  │── studio mcp ──HTTP──▶│ content router (content origin，独立站点) │◀── iframe（CSP sandbox）
 │ 薄客户端      │  （读本地文件上传、     │  /c/{cap}/{id}/v{n}/{path}  只读，无 cookie │
 └──────────────┘   本机开浏览器）       │ internal render listener (127.0.0.1:随机)  │◀── 服务端 headless Chromium
                                        └───────────────┬──────────────────────────┘
                                                        │ 唯一写入路径 versioning.Commit
                                     SQLite (studio.db) │ blobs/sha256/..  artifacts/<id>/ (HEAD 物化工作树)
```

核心不变量：

- **I1 唯一写入路径**：任何改变产物内容的操作都经 `versioning.Commit`，产生且只产生一个新版本；`artifacts/<id>/` 工作树只由物化器写。
- **I2 版本不可变**：`versions`、`version_files` 只插入不更新（软删除除外，见 5.4）；回滚 = 用旧版本清单生成新版本。
- **I3 只有 daemon 打开 `studio.db`**：MCP（两种）、CLI 一律走 HTTP API；daemon 对 home 持排他文件锁。
- **I4 内容与控制面隔离**：产物字节只从 content origin 提供，带 `CSP: sandbox`；app router 不提供产物字节（`/raw` 下载以 `Content-Disposition: attachment` + `CSP: sandbox` 返回）。
- **I5 所有 API 鉴权**：除 `/healthz`、静态 UI 资源、`/auth/login`、带签名的 `/c/*` 与 `/dl/*` 外，一律 401。

## 3. 部署模式

`studio serve --mode local|remote`（默认 local），同一个二进制。

| 项 | local（一人一机一 agent） | remote（一台服务器供多机 agent 共用） |
|---|---|---|
| 监听 | `--addr` 默认 `127.0.0.1:4810` | `--addr` 默认 `0.0.0.0:4810` |
| public URL | 自动 `http://127.0.0.1:<port>` | `--public-url` 必填（如 `https://as.example.com`） |
| content URL | 自动 `http://localhost:<port>`（与 127.0.0.1 不同站点，cookie 不共享） | `--content-url` 必填（如 `https://as-content.example.com`） |
| 启动校验 | — | content origin 与 public origin 完全相同时拒绝启动；同主机不同端口时打印警告（仍有 CSP sandbox + Origin 拒绝兜底） |
| 鉴权 | 必须 token；首次启动自动生成 admin token `local` 写入 `<home>/token`（0600） | 必须 token；首次启动生成 admin token `admin` 写入 `<home>/token`（0600），并提示用 `studio token create <name> --role agent` 为各 agent 签发 |
| 浏览器 | `--open-browser auto`：agent 首次活动时由 daemon 打开系统浏览器（见第 8 节） | `--open-browser never`；靠"跟随"标签页 + `viewUrl` + stdio 薄客户端本机代开 |
| cookie | `as_session`，无 Secure | public URL 为 https 时 `__Host-as_session` + Secure |
| 服务端渲染 | daemon 内置 internal render listener（`127.0.0.1:0`，只挂 content router），headless Chromium 访问它 | 同左；Docker 镜像内含 Chromium、ffmpeg、CJK 字体 |
| 空闲退出 | 被 `studio mcp`/CLI 自动拉起时带 `--idle-timeout 30m`；手动 `serve` 默认不退出 | 不退出 |
| TLS | 不需要 | 由反向代理终止（文档给 Caddy 示例）；daemon 只说 HTTP |

Host 路由：请求 `Host` 等于 public authority → app router；等于 content authority → content router；internal render listener 上的请求一律 content router；`/healthz` 在任何 Host 上可用（只返回 `{ok:true}`，供容器/代理健康检查）；其余请求遇到未知 Host → `421 misdirected_request`（防 DNS rebinding）。反向代理必须保留 `Host`。

## 4. 安全模型

### 4.1 身份

- **token**：`ast_` + base64url(32 随机字节)。库里只存 `sha256(token)`。名称规则 `^[a-z0-9][a-z0-9._-]{0,31}(/[a-z0-9][a-z0-9._-]{0,31}){0,3}$`（如 `mac/claude-code`），活跃 token 名唯一。角色：`admin`（含 token 管理）、`agent`（读写产物/项目/评论，不能管理 token）。
- **principal**（每个请求）：`{tokenName, role, actor: agent|user|system, agentLabel, mcpSessionId}`。
  - Bearer 请求：`actor=agent`；`agentLabel` 取值优先级：工具参数 `agent` > 请求头 `X-Studio-Agent` > MCP `initialize.clientInfo` 的 `name/version` > 空。长度 ≤64，去掉控制字符。
  - session cookie 请求：`actor=user`，`tokenName` = 签发该会话的 token 名，`agentLabel="workbench"`。
  - 迁移/后台任务：`actor=system`，`tokenName="system"`。
- 修改者 = `tokenName`；署名 = `agentLabel`。网关代理时多个 agent 共用一个 token，靠 `agentLabel` + `mcpSessionId` 区分，二者都写进版本记录。
- token 来源（CLI / 薄客户端）：`--token` > `STUDIO_TOKEN` > `--token-file` > `<home>/token`（仅本地模式）。

### 4.2 浏览器会话

- 一次性登录链接：`POST /api/auth/login-links {next}` → `{url, expiresAt}`，链接 `/auth/login?code=<32 字节随机>&next=/a/<id>`，TTL 120 秒、单次使用，库里存 hash。签发新登录码时在同一事务里删除已过期或已使用的登录码，过期会话在鉴权失败和 gc 时清理，两张表都不会无限增长。`GET /auth/login` 校验后签发会话 cookie 并 `303` 到 `next`（只接受以单个 `/` 开头的相对路径，保留其查询串，如 `/a/<id>?panel=history`）。
- 手工登录：`/login` 页粘贴 token → `POST /api/auth/session {token}`（同源 + Origin 校验）。
- cookie：HttpOnly、SameSite=Strict、Path=/、Max-Age 30 天、滑动续期（≤5 分钟写一次 `last_seen_at`）；值为 32 字节随机，库里存 hash。`DELETE /api/auth/session` 注销。

### 4.3 CSRF / Origin / DNS rebinding

app router 对所有请求（静态资源除外）：

1. 存在 `Origin` 且不等于 public origin（含字面量 `null`）→ `403 origin_forbidden`。
2. cookie 鉴权 + 非安全方法（POST/PUT/PATCH/DELETE）→ 必须带 `Origin` 且等于 public origin；`Sec-Fetch-Site: cross-site` → 403。
3. Bearer 鉴权不要求 `Origin`（CLI / agent 不发）。
4. WebSocket：cookie 握手必须 `Origin == public origin`；Bearer 握手可无 Origin。
5. Host 白名单见第 3 节。

### 4.4 内容隔离

- URL：`{contentOrigin}/c/{cap}/{artifactId}/v{n}/{path}`；`path` 为空时取该版本默认入口（沿用 `defaultViewPath`）。相对引用（`./tokens.css`、`../support.js`）在同一前缀下自然解析。
- `cap = {exp}.{sig}`，`sig = base64url(HMAC-SHA256(contentKey, "content|" + artifactId + "|" + exp))` 前 32 字符；`contentKey` 为 `<home>/content.key`（32 字节，0600，首启生成）。工作台 TTL 12h，服务端渲染 TTL 15min。常数时间比较；过期/错误 → 404（不区分，避免探测）。
- 版本内容按 `version_files` 清单从 blob 读取，`ETag = "sha256"`，`Cache-Control: private, max-age=31536000, immutable`（版本不可变）。
- 每个 content 响应头：
  - `Content-Security-Policy: sandbox allow-scripts allow-forms allow-modals allow-popups allow-downloads; frame-ancestors <publicOrigin>`（**不含** `allow-same-origin` → 文档为不透明源，发出的请求 `Origin: null`，被 4.3 规则 1 拒绝）
  - `X-Content-Type-Options: nosniff`、`Referrer-Policy: no-referrer`（避免 cap 经 Referer 泄漏）
- content router 不读 cookie、不挂任何 `/api`、`/mcp`、`/ws` 路由。
- 工作台 iframe 同时加 `sandbox="allow-scripts allow-forms allow-modals allow-popups allow-downloads"`（去掉 `allow-same-origin`）。
- **桥接脚本**：工作台预览 URL 带 `?studio_bridge=1` 时，content router 对 `text/html` 响应在首个 `<head…>` 之后（无则在开头）注入 `<script src="/__studio/bridge.js" data-parent-origin="<publicOrigin>"></script>`，存储字节不变；导出与服务端渲染不带该参数。`/__studio/bridge.js` 为内嵌静态脚本，只接受 `event.source === window.parent && event.origin === parentOrigin` 的消息：
  - `{type:"studio:time", time, frame, fps}` → 设置 `window.__STUDIO_TIME__`，派发 `CustomEvent('studio:time')`，调用 `__STUDIO_RENDER__(time)` 或 `__STUDIO_SET_TIME__(time)`（存在者）。
  - `{type:"studio:goto", target}` → 在帧内切换 `[data-artboard]`/`[id]` 可见性并滚动；找不到时回发 `{type:"dc:goto", target}` 给父窗口。
  这样 Design 原型与 Motion 时间轴不再依赖同源访问（修复 G9）。
- 已知代价：产物内 `localStorage`/`sessionStorage`/`IndexedDB`、同源嵌套 iframe 不可用。page 类型 manifest 声明 `local-storage` 时 `check` 给 warning。

### 4.5 攻击面清单（验收必测）

| 攻击 | 期望 |
|---|---|
| 无 token / 错误 token / 已吊销 token 调 `/api/*`、`/mcp`、`/ws` | 401 |
| agent 角色调 `/api/tokens` | 403 |
| `Origin: null` 或第三方 Origin 调 `/api/*`（带有效 token 或 cookie） | 403 |
| 产物 JS 跨源 `fetch('<public>/api/artifacts', {method:'DELETE', credentials:'include'})` | 403，且无数据变化（headless Chromium 实测） |
| 未知 Host（如 `evil.test`）访问 | 421 |
| `/c/` 错误签名 / 过期 cap / 他人 artifactId 套用 cap | 404 |
| 路径穿越：`../`、`%2e%2e/`、绝对路径、`\`、NUL、符号链接、大小写冲突 | 400 `unsafe_path`，无写入 |
| content 响应 | 必带上述 CSP、nosniff、no-referrer |
| 登录码重放 / 过期 | 第二次 400，过期 400 |
| `next=//evil.test` | 忽略，跳 `/` |

## 5. 数据模型

### 5.1 磁盘布局（`<home>`，默认 `~/.artifact-studio`）

```
studio.db            SQLite（WAL），只有 daemon 打开
daemon.lock          排他锁（unix flock / windows LockFileEx）
daemon.json          {url, contentUrl, addr, pid, mode, version}，不含 token
token                bootstrap admin token，0600
content.key          内容签名密钥，0600
blobs/sha256/ab/<64hex>   内容寻址 blob（只读 0444），写入走 blobs/tmp/ + 校验 + rename
artifacts/<id>/      HEAD 版本的物化工作树（沿用 v1 位置，迁移时零拷贝）
exports/<id>/        导出产物（非版本化缓存）
backups/             迁移前的 VACUUM INTO 备份
migrations/v2-report.json
custom-types/        不变
```

### 5.2 表结构（`PRAGMA user_version = 2`）

```sql
CREATE TABLE projects (
  id TEXT PRIMARY KEY,                       -- uuid
  slug TEXT NOT NULL UNIQUE,                 -- ^[a-z0-9][a-z0-9-]{0,62}$；默认项目 slug='default'
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  design_system_id TEXT REFERENCES artifacts(id) ON DELETE SET NULL,  -- 项目默认 DS
  created_by TEXT NOT NULL,
  created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE TABLE artifacts (
  id TEXT PRIMARY KEY,                       -- uuid；URL 稳定标识
  project_id TEXT NOT NULL REFERENCES projects(id),
  type TEXT NOT NULL,
  title TEXT NOT NULL,
  current_version INTEGER NOT NULL,          -- HEAD 版本号（≥1）
  materialized_version INTEGER NOT NULL DEFAULT 0,  -- 工作树实际对应的版本号
  design_system_id TEXT,                     -- 已安装 DS（artifact id）
  design_system_version INTEGER,             -- 已安装的 DS 版本号
  created_by TEXT NOT NULL,                  -- token 名
  created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
  deleted_at TEXT                            -- 软删除
);
CREATE INDEX idx_artifacts_project ON artifacts(project_id, deleted_at, updated_at DESC);
CREATE TABLE blobs (sha256 TEXT PRIMARY KEY, size INTEGER NOT NULL, created_at TEXT NOT NULL);
CREATE TABLE versions (
  id TEXT PRIMARY KEY,
  artifact_id TEXT NOT NULL REFERENCES artifacts(id) ON DELETE CASCADE,
  number INTEGER NOT NULL,                   -- 1,2,3…
  kind TEXT NOT NULL CHECK (kind IN ('create','publish','edit','rollback','file','dc_patch','data','csv_import','ds_generate','ds_install','taste','migrate')),
  message TEXT NOT NULL DEFAULT '',
  actor TEXT NOT NULL CHECK (actor IN ('agent','user','system')),
  token_name TEXT NOT NULL,
  agent_label TEXT NOT NULL DEFAULT '',
  mcp_session_id TEXT NOT NULL DEFAULT '',
  restored_from INTEGER,                     -- rollback 来源版本号
  file_count INTEGER NOT NULL, total_bytes INTEGER NOT NULL,
  created_at TEXT NOT NULL,
  UNIQUE (artifact_id, number)
);
CREATE TABLE version_files (
  version_id TEXT NOT NULL REFERENCES versions(id) ON DELETE CASCADE,
  path TEXT NOT NULL,
  blob_sha256 TEXT NOT NULL REFERENCES blobs(sha256),
  size INTEGER NOT NULL,
  PRIMARY KEY (version_id, path)
);
CREATE TABLE comments (
  id TEXT PRIMARY KEY,
  artifact_id TEXT NOT NULL REFERENCES artifacts(id) ON DELETE CASCADE,
  version_number INTEGER NOT NULL,           -- 评论时所看的版本
  parent_id TEXT REFERENCES comments(id) ON DELETE CASCADE,
  actor TEXT NOT NULL, token_name TEXT NOT NULL, author TEXT NOT NULL,  -- author=显示名
  body TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','resolved')),
  anchor_json TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE TABLE tokens (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, role TEXT NOT NULL CHECK (role IN ('admin','agent')),
  secret_sha256 TEXT NOT NULL UNIQUE,
  created_at TEXT NOT NULL, last_used_at TEXT, revoked_at TEXT
);
CREATE UNIQUE INDEX idx_tokens_active_name ON tokens(name) WHERE revoked_at IS NULL;
CREATE TABLE sessions (id_sha256 TEXT PRIMARY KEY, token_name TEXT NOT NULL, created_at TEXT NOT NULL, expires_at TEXT NOT NULL, last_seen_at TEXT NOT NULL);
CREATE TABLE login_codes (code_sha256 TEXT PRIMARY KEY, token_name TEXT NOT NULL, next_path TEXT NOT NULL, expires_at TEXT NOT NULL, used_at TEXT);
CREATE TABLE activity (
  id INTEGER PRIMARY KEY AUTOINCREMENT, ts TEXT NOT NULL,
  actor TEXT NOT NULL, token_name TEXT NOT NULL, agent_label TEXT NOT NULL DEFAULT '',
  project_id TEXT, artifact_id TEXT, action TEXT NOT NULL, version_number INTEGER
);
```

### 5.3 不变量（由测试保证）

- `artifacts.current_version = max(versions.number)`；版本号连续无洞。
- `version_files` 引用的 blob 文件存在且 `sha256(文件) == blob_sha256`。
- `materialized_version == current_version` 时，工作树文件集合与内容 == HEAD 清单（忽略空目录）。
- 路径规则：相对、`/` 分隔、段非空、无 `.`/`..`、无 `\`、`:`、NUL、控制字符；≤512 字节；≤16 层；不得以 `.studio` 开头；同一清单内按"Unicode NFC 规范化 + Unicode 大小写折叠（`golang.org/x/text` 的 `norm.NFC` 与 `cases.Fold`）"得到的键不得冲突，文件与目录之间同样适用（macOS APFS 对规范化与大小写不敏感，Windows 对大小写不敏感）；路径按原样存储，不做改写。
- 限额（可配置）：单 blob ≤100 MiB、单请求体 ≤64 MiB、单版本 ≤5000 文件且 ≤1 GiB。

### 5.4 删除与 GC

- `DELETE /api/artifacts/{id}` = 软删除（`deleted_at`），列表默认隐藏，`POST /api/artifacts/{id}/restore` 恢复。
- `studio gc [--purge-after 30d] [--blob-grace 24h] --json`（及 daemon 每 6 小时一次，用默认值）：CLI 经 `POST /api/admin/gc {purgeAfter, blobGrace}`（仅 admin）由 daemon 执行；硬删除软删除超过 `purgeAfter` 的产物（含版本、评论、工作树）；删除未被任何 `version_files` 引用且创建超过 `blobGrace` 的 blob（文件与行）。返回 `{purgedArtifacts, deletedBlobs, freedBytes}`。
- `studio stop [--json]`：读 `<home>/daemon.json`，以 `<home>/token` 调 `POST /api/admin/shutdown`（仅 admin），等待进程退出；未运行时返回 `{running:false}` 且退出码 0。
- 空闲退出：`--idle-timeout` 计时以"最后一次 HTTP 请求或 WS 消息"为准，且存在已连接的工作台 WS 时不退出。

## 6. 写入路径（`internal/versioning`）

```go
type Change struct { Path string; Delete bool; Content []byte; BlobSHA256 string }  // Content 与 BlobSHA256 二选一
type CommitRequest struct {
    ArtifactID string; BaseVersion *int   // nil = 不做乐观锁（工作台、data、edit 可选）
    Kind, Message string; Principal Principal
    Changes []Change; ReplaceAll bool       // ReplaceAll: 结果清单 == Changes 中的非删除项
}
func (s *Service) Commit(ctx context.Context, req CommitRequest) (*CommitResult, error)  // CommitResult{Version, Unchanged bool}
func (s *Service) Rollback(ctx, artifactID string, to int, base *int, p Principal, msg string) (*CommitResult, error)
func (s *Service) Diff(ctx, artifactID string, from, to int) (*Diff, error)
func (s *Service) EnsureMaterialized(ctx, artifactID string) (workDir string, err error)
```

流程（每个产物一把进程内互斥锁；daemon 是唯一进程）：

1. 读 HEAD 清单；`BaseVersion != nil && *BaseVersion != head` → `ErrConflict{Current: head}`（HTTP 409 `version_conflict`）。
2. 校验路径与限额；内容写 blob（流式算 sha256、去重、原子 rename）；引用的 `BlobSHA256` 必须已存在（否则 `blob_missing`）。
3. 计算新清单；与 HEAD 相同 → `Unchanged=true`，不建版本。
4. 单个 SQLite 事务：插入 `versions`、`version_files`、`activity`，更新 `artifacts.current_version/updated_at`（及 DS 安装字段等元数据）。
5. 物化：按 HEAD↔新清单差异写入/删除工作树文件（原子写），成功后更新 `materialized_version`。物化失败不回滚已提交的版本，`EnsureMaterialized` 在下次读取前和 daemon 启动时补齐。
6. 广播 `version.created` 事件；交给 presenter（第 8 节）。

需要"先算后写"的现有逻辑全部改成纯函数产出 `[]Change`：`store` 的 data set/patch/delete/batch、`GenerateDesignSystem`、`InstallDesignSystem`、taste apply、CSV import、`dc.PatchRange/PatchText/PatchProps`、`registry.Scaffold`（先在临时目录生成再收集为 Changes）。

**DS 安装**：Changes = 目标的 `project/design-system/tokens.css`、`project/design-system/manifest.json`、`project/tokens.css`（与现行为一致）；同一事务内写 `design_system_id/design_system_version`。

## 7. HTTP API（app router，需鉴权）

错误体统一 `{error: string, code: string, details?: object}`。

### 7.1 认证与管理
| 方法 路径 | 说明 |
|---|---|
| `GET /healthz` | 任何 Host，免鉴权，`{ok:true}` |
| `GET /api/health` | `{ok, version, mode, publicUrl, contentUrl, schemaVersion}`（不再暴露 home 路径） |
| `GET /api/auth/whoami` | `{tokenName, role, actor}` |
| `POST /api/auth/login-links` | `{next?}` → `{url, expiresAt}` |
| `GET /auth/login?code&next` | 发 cookie，303 |
| `POST /api/auth/session` / `DELETE /api/auth/session` | 粘贴 token 登录 / 注销 |
| `GET/POST /api/tokens`，`DELETE /api/tokens/{name}` | admin：列表 / `{name, role}` 创建（明文只返回一次）/ 吊销 |

### 7.2 项目
| `GET /api/projects` | `{projects:[{id, slug, name, description, designSystemId, artifactCount, updatedAt}]}` |
| `POST /api/projects` | `{name, slug?, description?, designSystemId?}` → 201；缺省 slug 由 name 推导：小写、非 `[a-z0-9]` 连续段替换为 `-`、去首尾 `-`（`Field Notes` → `field-notes`），推导结果冲突时追加 `-2`、`-3`… |
| `GET/PATCH /api/projects/{idOrSlug}` | PATCH `{name?, description?, designSystemId?: string|null}` |

### 7.3 产物与版本
| 方法 路径 | 请求 | 响应 |
|---|---|---|
| `GET /api/artifacts?project&type&q&includeDeleted&limit&cursor` | | `{artifacts:[Artifact], nextCursor}` |
| `POST /api/artifacts` | `{project?, type, title?, files?: FileInput[], replaceAll?, designSystemId?, message?, check?=true}`；默认 = 模板脚手架 ∪ files；项目有默认 DS 且类型支持 DS 时自动安装（同一个 v1） | 201 `PublishResult` |
| `GET /api/artifacts/{id}` | | `{artifact, typeSpec, version: VersionMeta, files:[FileMeta], designSystem: DSStatus|null}`，`ETag: "v{n}"` |
| `PATCH /api/artifacts/{id}` | `{title?, project?}`（元数据，不产生版本） | `{artifact}` |
| `DELETE /api/artifacts/{id}` / `POST …/restore` | | `{deleted:true}` / `{artifact}` |
| `POST /api/artifacts/{id}/versions` | `{baseVersion (必填), files?, delete?: string[], replaceAll?, message?, check?=true}`；`If-Match: "v{n}"` 等价于 baseVersion | 201 `PublishResult` / 200 `{unchanged:true,…}` / 409 / 422 |
| `POST /api/artifacts/{id}/edits` | `{baseVersion?, path, edits:[{oldString, newString, replaceAll?}], message?, check?=true}` 逐条应用、全有或全无；非 `replaceAll` 时 oldString 必须恰好出现一次 | 201 `PublishResult` / 422 `edit_no_match {editIndex, occurrences}` |
| `POST /api/artifacts/{id}/rollback` | `{toVersion, baseVersion?, message?}` | 201 `PublishResult`（`version.restoredFrom = toVersion`） |
| `GET /api/artifacts/{id}/versions?limit&before` | | `{versions:[VersionMeta], nextBefore}` |
| `GET /api/artifacts/{id}/versions/{n}` | | `{version: VersionMeta, files:[FileMeta]}` |
| `GET /api/artifacts/{id}/diff?from&to` | | `{from, to, added:[FileMeta], deleted:[FileMeta], modified:[{path, from:FileMeta, to:FileMeta}]}` |
| `GET /api/artifacts/{id}/files?version` | | `{version, files:[FileMeta]}` |
| `GET /api/artifacts/{id}/file?path&version` | | `{path, version, sha256, size, encoding:"utf8"|"base64", content}` |
| `GET /api/artifacts/{id}/raw/{path…}?version` | | 原始字节，`Content-Disposition: attachment`，`CSP: sandbox` |
| `GET /api/artifacts/{id}/content-url?version` | | `{baseUrl, version, expiresAt}`（`baseUrl` 以 `/` 结尾） |
| `PUT /api/artifacts/{id}/file?path` | `{content}`，可选 `If-Match`（工作台写入，kind=file） | `{path, bytes, version}` |
| `POST /api/artifacts/{id}/dc/patch` | 同现有（kind=dc_patch） | `{path, content, version}` |
| data：`GET/PUT/PATCH/DELETE …/data`、`POST …/data/batch` | 同现有 + 可选 `baseVersion`（kind=data，batch 一次一个版本） | 写入返回 `{ok, version}` |
| `POST …/sheets/eval`、`POST …/sheets/import-csv` | 同现有（import 为 kind=csv_import） | |
| comments：`GET/POST …/comments`、`…/{cid}/reply`、`…/{cid}/resolve`、`GET /api/comments/pending?project&artifact` | author 由 principal 决定；`versionNumber` 默认 HEAD | |
| `POST …/check?version` | | `CheckResult` |
| `POST …/design-system/generate`、`POST …/design-system/install {designSystemId?, baseVersion?}`、`GET …/design-system` | install 缺省用项目默认 DS 的最新版本；`baseVersion` 可选（给出且落后 → 409） | 200 `PublishResult` / `DSStatus` |
| `POST …/taste`、`POST …/snapshot`、`POST …/export` | 同现有；渲染走 internal render listener 的签名 content URL；返回 `downloadUrl`（`/dl/{cap}/…`，15 分钟有效，可直接 curl） | |
| `POST /api/blobs` | 原始字节流；可选 `X-Content-SHA256: <hex>` 校验 | 201 `{sha256, size}` |
| `HEAD /api/blobs/{sha256}` | | 200 / 404 |
| `GET /api/activity?project&limit` | | `{activity:[…]}` |
| `POST /api/artifacts/{id}/open` | `{preferEmbedded?}` | `{viewUrl, presented}` |

类型：

```ts
FileInput   = { path: string; content?: string; encoding?: 'utf8'|'base64'; blob?: string }  // content/blob 二选一
FileMeta    = { path: string; size: number; sha256: string; contentType: string }
Artifact    = { id, projectId, type, title, currentVersion, designSystemId?, designSystemVersion?, createdBy, createdAt, updatedAt, deletedAt? }  // 不再含 rootDir
VersionMeta = { number, kind, message, actor, tokenName, agentLabel, createdAt, restoredFrom?, fileCount, totalBytes,
                changes: { added: string[]; modified: string[]; deleted: string[] } }   // 相对 number-1
PublishResult = { artifact: Artifact; version: VersionMeta; unchanged: boolean; viewUrl: string;
                  diagnostics?: CheckResult; presented: Presented }
DSStatus    = { designSystemId, installedVersion, latestVersion, outdated: boolean }
Presented   = { mode: 'navigated'|'opened_browser'|'already_visible'|'none'; clientCount: number; viewUrl: string; loginUrl?: string; hint?: string }
```

补充约定：`nextBefore` = 本页最小版本号（作为下一页 `before` 传入）；`nextCursor` 为不透明字符串，最后一页为 `null`；项目 slug 重复 → 409 `conflict`；`FileInput` 同时给 `content` 与 `blob` → 400；对非 UTF-8 文件做 edit → 422 `not_text`；限额由 `serve --max-blob-bytes`、`--max-request-bytes` 配置。

错误码：`unauthorized`(401)、`forbidden`/`origin_forbidden`(403)、`not_found`(404)、`version_conflict`(409，`details:{currentVersion}`)、`base_version_required`(428)、`unsafe_path`/`invalid_request`(400)、`edit_no_match`/`path_not_found`/`blob_missing`(422)、`too_large`(413)、`misdirected_request`(421)。

## 8. 实时可见：WebSocket 与 presenter（需求 4）

服务端 → 客户端事件：`{type, projectId?, artifactId?, actor?: {actor, tokenName, agentLabel}, payload, timestamp}`，类型：`version.created`（payload `{artifact, version}`）、`artifact.created|updated|deleted|restored`、`project.created|updated`、`comment.created|updated`、`agent.activity`（`{action, artifactId, projectId, versionNumber?}`）、`workbench.navigate`（定向，`{path, reason}`）。

客户端 → 服务端：`{type:"hello", clientId, follow, path}`、`{type:"state", follow, path, visible, focused}`（变化时发）。daemon 记录每个连接的 follow / path / 最后聚焦时间。

presenter 规则（触发：agent 的 create / publish / edit / rollback / data 写 / open）：

1. 有 `follow=true` 的已连接标签 → 选最近聚焦的那个；其 path（忽略查询串）不是 `/a/{id}` 时发 `workbench.navigate`；`presented.mode = navigated`（已在该页则 `already_visible`，不导航，保留 `?panel=history` 等状态）。标签收到 `version.created` 后自行刷新 iframe（新版本 URL 天然失效缓存）。
2. 无跟随标签、local 模式、`--open-browser auto`、未要求 `prefer_embedded`、且**本会话**尚未开过 → daemon 生成一次性登录链接并调用系统 opener（`open`/`xdg-open`/`rundll32`）；`mode = opened_browser`。会话键 = MCP session id，否则 `tokenName|agentLabel`；记录在内存（daemon 重启后重置）。用户关掉标签后不会被反复打扰，显式 `open` 除外。
3. 其他情况 `mode = none`，返回 `viewUrl`、`loginUrl`（120 秒一次性）和 `hint`；stdio 薄客户端看到 `none` 且非 `prefer_embedded` 时在本机打开 `loginUrl`（每进程一次）。
4. 有连接但都关闭了跟随 → 不导航、不开新窗，`mode = none`，`hint` 说明。

`prefer_embedded` 来源：工具参数、请求头 `X-Studio-Prefer-Embedded: 1`、`studio mcp --prefer-embedded`。工作台顶栏提供"跟随 agent"开关（默认开，localStorage 记忆）。

系统 opener：环境变量 `STUDIO_OPENER` 非空时，daemon 与 stdio 薄客户端都改为执行 `$STUDIO_OPENER <url>`（不经 shell），否则用 `open`/`xdg-open`/`rundll32 url.dll,FileProtocolHandler`。验收脚本统一设置它，任何测试都不得打开用户真实浏览器；Go 测试同样必须注入 opener。

## 9. MCP

### 9.1 传输

- **Streamable HTTP**：daemon 挂 `/mcp`（mcp-go `server.NewStreamableHTTPServer`），Bearer 必填，Origin 规则同 4.3；`WithHTTPContextFunc` 把 principal 放进 ctx；`AddAfterInitialize` 钩子把 `clientInfo` 记到会话。远程 agent 直接连，文件内容内联在工具参数里。
- **stdio 薄客户端** `studio mcp [--server URL] [--token-file F] [--agent NAME] [--prefer-embedded]`：用 mcp-go client 连 `{server}/mcp`，工具列表与 schema 完全取自服务端；本地拦截三件事：`files[].local_path` / `studio_upload.local_path` → 流式 `POST /api/blobs` 后替换成 `blob`；`save_to` → 下载 `downloadUrl` 写本地；`presented.mode == none` → 本机打开 `loginUrl`。署名：无 `--agent` 时把宿主 `initialize.clientInfo`（`name/version`）作为上游署名（通过上游 clientInfo 或 `X-Studio-Agent`）。不带 `--server` 时连本地 daemon（读 `daemon.json`，未运行则以 `--idle-timeout 30m` 拉起）。该包禁止依赖 `internal/store`（测试强制）。
- 删除：MCP 直开 `studio.db`、daemon 不可达时的本地兜底创建、`/api/artifacts/{id}/notify` 内部端点、返回 `rootDir`。

### 9.2 工具命名（已定：改名为 `studio_*`）

用户已确认改名为 `studio_*`（snake_case），旧名 `Artifact`/`ArtifactData`/`ArtifactComments` 不保留别名。理由：Claude Code 内置工具同名 `Artifact`/`ArtifactData`/`ArtifactComments`，描述高度重叠但语义不同（claude.ai 发布 vs 本平台）；Claude Code 延迟加载工具时只按名字列出，`mcp__artifact-studio__Artifact` 与内置 `Artifact` 易被混用；snake_case 满足各家函数名约束（`^[a-zA-Z0-9_-]{1,64}$`）。拆成按动作的多个小工具，使每个动作的参数都能在 schema 里严格类型化，并避免顶层 `oneOf`（部分客户端/模型不支持）。

### 9.3 工具 schema

所有工具都接受可选 `agent: string`（≤64，自报署名）。服务端按工具/动作校验：缺必填、出现与该动作无关的参数、类型不符一律 `isError` + `{code:"invalid_params", message}`。

| 工具 | 参数（`?` 可选） | 结果 |
|---|---|---|
| `studio_quickstart` | `type?: enum[9 类]\|string`、`intent?: string`、`project?: string` | `{recommendedType, typeSpec, guide (markdown), starterFiles:[{path, size, content?}], designSystem: {id, version, name, cssVariables[], designMd (≤4KB)}\|null, project}` |
| `studio_publish` | `artifact_id?`、`project?`、`type?`（新建必填）、`title?`、`files?: [{path, content?, encoding?: enum[utf8,base64], blob?, local_path?}]`、`delete?: string[]`、`replace_all?: boolean`、`base_version?: integer`（更新必填）、`message?`、`check?: boolean=true`、`prefer_embedded?: boolean` | `PublishResult` |
| `studio_edit` | `artifact_id`、`path`、`edits: [{old_string, new_string, replace_all?: boolean}]`（1..50）、`base_version?`、`message?`、`check?`、`prefer_embedded?` | `PublishResult` |
| `studio_read` | `artifact_id`、`version?: integer`、`path?: string`、`paths?: string[]`（≤20） | 无 path：元数据 + 文件清单 + DSStatus；有 path：`{files:[{path, sha256, size, encoding, content}]}` |
| `studio_list` | `project?`、`type?`、`query?`、`limit?: integer 1..200`、`include_deleted?: boolean` | `{artifacts:[…]}` |
| `studio_history` | `artifact_id`、`limit?`、`before?: integer`、`from_version?`、`to_version?` | `{versions:[VersionMeta], diff?}`（同时给 from/to 时附文件级 diff） |
| `studio_rollback` | `artifact_id`、`to_version: integer`、`base_version?`、`message?` | `PublishResult` |
| `studio_delete` | `artifact_id` | `{deleted:true, restoreHint}` |
| `studio_open` | `artifact_id?`、`project?`、`prefer_embedded?` | `{viewUrl, presented}` |
| `studio_check` | `artifact_id`、`version?` | `CheckResult` |
| `studio_snapshot` | `artifact_id`、`path?`、`width?`、`height?`、`theme?: enum[light,dark]`、`save_to?` | PNG `image` content + `{downloadUrl, size, savedTo?}` |
| `studio_export` | `artifact_id`、`format: enum[png,pdf,html,figma-html,zip,pptx,docx,md,xlsx,csv,json,svg,mp4,gif,css,design-md]`、`width?`、`height?`、`theme?`、`landscape?`、`fps?`、`duration_sec?`、`sheet_name?`、`save_to?` | `{downloadUrl, size, mimeType, savedTo?}` |
| `studio_upload` | `content_base64?` \| `local_path?`（二选一） | `{blob, size}` |
| `studio_data` | `action: enum[get,list,set,patch,delete,batch]`、`artifact_id`、`path?`、`value?: any`、`patch?: object`、`operations?: [{action: enum[set,patch,delete], path, value?}]`、`base_version?`、`message?` | 读：`{path, value}`/`{entries}`；写：`{ok, version}` |
| `studio_comments` | `action: enum[list,add,reply,resolve,pending]`、`artifact_id?`、`project?`、`comment_id?`、`body?`、`anchor?: {artboard?, selector?, summary?, x?, y?, width?, height?, time_sec?, tab_id?, cell_ref?}`、`version?`、`include_resolved?` | `{comments}` / `{comment}` / `{ok}` |
| `studio_project` | `action: enum[list,create,update]`、`project?`（update 必填）、`name?`、`slug?`、`description?`、`design_system_id?`（空串=清除） | `{projects}` / `{project}` |
| `studio_design_system` | `action: enum[status,install,generate,taste]`、`artifact_id`、`design_system_id?`、`base_version?`、`url?`、`apply_to_tokens?` | `DSStatus` / `PublishResult` / `{profile, tokens}` |

动作-参数矩阵（`studio_data`）：get/list 允许 `path`；set 必填 `path,value`；patch 必填 `path,patch`；delete 必填 `path`；batch 必填 `operations`。`studio_comments`：list 必填 `artifact_id`；add 必填 `artifact_id,body`；reply 必填 `artifact_id,comment_id,body`；resolve 必填 `artifact_id,comment_id`；pending 可选 `project`/`artifact_id`。`studio_project`：create 必填 `name`；update 必填 `project`。`studio_design_system`：install 可选 `design_system_id`（缺省用项目默认）；taste 必填 `url`。

冲突结果示例：`{code:"version_conflict", message:"artifact is at v7, you sent base_version 5", details:{currentVersion:7, hint:"studio_read the artifact, merge your change, publish again with base_version 7"}}`。

### 9.4 服务端 instructions（initialize 下发，≤1500 字符）

```
Artifact Studio hosts versioned design artifacts (design, design-system, slides, whiteboard, docs, sheets, data, motion, page) grouped into projects. The user watches a live canvas while you work.
1. Call studio_quickstart(type, project) before creating a new kind of artifact: it returns the authoring guide, starter files and the project's design system.
2. Create with studio_publish(type, title, files). Update with studio_publish(artifact_id, base_version, files) or small studio_edit(old_string→new_string). Content travels in the call; never write to the server's disk.
3. Always pass the base_version you last read. On version_conflict: studio_read, merge, retry with the returned version.
4. Every write returns check diagnostics; fix errors before telling the user you are done.
5. The canvas opens or follows automatically. If presented.mode is "none", give the user viewUrl.
6. Each write is an immutable version with you as author; studio_history and studio_rollback recover earlier states.
Binary or large files: studio_upload then reference {path, blob}.
```

## 10. CLI

- 所有产物命令（create/list/open/check/snapshot/export/data/comments/ds/taste）改为 HTTP API 客户端（新包 `internal/client`），支持 `--server`/`--token`；从不打开 `studio.db`。本地模式下 daemon 未运行时以 `--idle-timeout 30m` 拉起（修复 G8）。
- 新增：`studio token create|list|revoke`、`studio login`（打印/打开一次性登录链接）、`studio project list|create`、`studio publish [<id>] --type T --dir D [--project P]`（目录整体发布；`create` 同样支持 `--project`）、`studio history <id>`、`studio rollback <id> <version>`、`studio gc`、`studio stop`。
- `types list`、`skill install` 保持本地；SKILL.md 改为"连接 MCP 后以服务端 instructions 为准"。

## 11. 工作台

- 路由：`/` 项目列表 + 最近活动；`/p/{slug}` 项目内产物列表（类型筛选、搜索、新建、已删除/恢复）；`/a/{id}` 画布；`/a/{id}?v=N` 只读预览历史版本；`/login`。
- 画布顶栏：项目面包屑、版本徽标（`v12 · mac/claude-code · claude-code 1.2 · 2 分钟前`）、"跟随 agent"开关、历史按钮。
- 版本历史抽屉：版本列表（号、作者 token、署名、时间、消息、kind、增删改计数；同一作者 5 分钟内连续版本折叠成组）；选中 → 该版本 iframe 预览 + 变更文件列表；选两版 → 文件级 diff，文本文件并排/统一行 diff（允许引入 `diff` npm 包）；"回滚到此版本"确认后调用 rollback。
- iframe 一律用 `content-url` 返回的签名基址 + 版本号；版本变化即换 URL，不再用 `?v=revision`。
- 未登录访问任何工作台路由 → 进入 `/login?next=<原路径+查询>`，登录后回到原路由。`/`、`/login`、`/p/*`、`/a/*` 的 HTML 外壳与 `/assets/*` 免鉴权，其余仍按第 4 节。
- 查询参数：`?panel=history` 打开历史抽屉；`&v=N` 为抽屉内选中版本（画布仍显示 HEAD）；`&from=A&to=B` 为两版对比（与 `v` 互斥，设置一方清除另一方）；不带 `panel` 的 `?v=N` 为画布只读预览版本 N。

### 11.1 UI 验收契约（`data-testid`，S5/S6 验收脚本依赖，不得改名）

| testid | 位置 | 约定 |
|---|---|---|
| `login-form`、`token-input`、`login-submit`、`login-error` | `/login` | 错误 token 显示 `login-error` |
| `logout` | 全局顶栏 | 调 `DELETE /api/auth/session` 后进入 `/login` |
| `connection-status` | 全局顶栏 | `data-connected="true|false"` 反映 WS 状态 |
| `follow-toggle` | 全局顶栏（所有已登录路由） | 按钮，`aria-pressed` 反映跟随状态，默认 `true`，localStorage 记忆 |
| `project-card` | `/` | `data-slug`；点击进入 `/p/{slug}` |
| `activity-item` | `/` 最近活动 | `data-artifact-id`；文本含产物标题与 agentLabel；随 `agent.activity` 实时追加 |
| `new-project`、`project-name-input`、`project-create-submit` | `/` | 创建后跳到 `/p/{slug}` |
| `artifact-row` | `/p/{slug}` | `data-id`、`data-type`，已删除行 `data-deleted="true"`；点击进入 `/a/{id}`；随 WS 事件实时增删 |
| `artifact-search` | `/p/{slug}` | 文本框，按标题过滤 |
| `type-filter` | `/p/{slug}` | 原生 `<select>`，option value 为类型 id，`""` 表示全部 |
| `show-deleted` | `/p/{slug}` | 点击切换显示已删除产物 |
| `artifact-restore` | 已删除的 `artifact-row` 内 | 调 restore |
| `new-artifact`、`new-artifact-type`（原生 `<select>`，value 为类型 id）、`new-artifact-title`、`new-artifact-submit` | `/p/{slug}` | 在该项目内创建，成功后跳到 `/a/{id}` |
| `breadcrumb-project` | 画布顶栏 | 文本为项目名，点击回 `/p/{slug}` |
| `version-badge` | 画布顶栏 | `data-version` = 画布显示的版本号；文本含 `v{n}`、tokenName、agentLabel、相对时间 |
| `canvas-frame` | 画布 | 展示产物 HTML 的主 iframe：`src` 为 content origin 签名 URL（含 `/{id}/v{n}/`），`sandbox` 属性存在且不含 `allow-same-origin`；新版本到达后不整页刷新、只换 `src` |
| `readonly-banner` | `/a/{id}?v=N` | 只读预览提示 |
| `history-toggle` | 画布顶栏 | 打开/关闭抽屉（同步 `?panel=history`） |
| `history-panel` | 抽屉 | |
| `version-item` | 抽屉 | `data-number`；文本含消息、tokenName、agentLabel、kind、增删改计数；点击其主体选中该版本（`&v=N`） |
| `version-compare` | 每个 `version-item` 内的复选框 | 勾选两个版本 → `&from=min&to=max`；点击不触发选中 |
| `version-group` | 抽屉 | 相邻且 `(tokenName, agentLabel)` 相同、相邻间隔 ≤5 分钟的 ≥2 个版本折叠为组；`data-count`、`aria-expanded`；展开时渲染其中的 `version-item` |
| `version-preview-frame` | 抽屉 | 选中版本的预览 iframe，规则同 `canvas-frame` |
| `diff-file` | 抽屉 | 当前变更列表（选中版本相对 N-1，或 from/to 对比，同一时刻只渲染一份）；`data-path`、`data-status="added|modified|deleted"`；点击显示 `diff-view` |
| `diff-view` | 抽屉 | 所选文本文件的行级 diff（含旧行与新行文本） |
| `version-restore`、`confirm-restore` | 抽屉选中版本详情（不在 `version-item` 内） | 页面内确认框（不得用 `window.confirm`），确认后调 rollback 并带 `baseVersion` |
| `ds-status` | 画布顶栏（产物装有 DS 时） | `data-outdated="true|false"`，文本含已装/最新 DS 版本 |
| `ds-sync` | `ds-status` 内，仅 outdated 时 | 调 `design-system/install`（缺省项目默认 DS 最新版本，带 `baseVersion`），完成后徽标与 `ds-status` 实时更新 |

## 12. Design System 与校验

- DS 是 `design-system` 类型产物，天然有版本。项目可设默认 DS；项目内新建支持 DS 的产物自动安装默认 DS 最新版本。
- 安装记录 `design_system_id + design_system_version`；DS 出新版本后，依赖产物 `DSStatus.outdated=true`，工作台提示"同步"，调用 install 生成新版本。
- `check` 覆盖面扩展（修复 G7）：DS 已安装时，原始色值、对比度、缺失资源检查扩展到所有 HTML 类入口（page 的 `*.html`、data 的 `project/*.html`、motion 的 `project/scenes/*.html`），并保留 design/slides 现有检查；page 声明 `local-storage` 能力给 warning（见 4.4）。
- publish / edit / create 默认在新 HEAD 上运行 check，诊断随结果返回，不阻止提交。
- quickstart 按类型返回写作规范（`internal/guides/<type>.md`，go:embed），每个指南必须包含以下 5 个二级标题（整行精确匹配）：`## Entry`、`## Layout`、`## Design system`、`## Checks`、`## Example`；`starterFiles` 必须能通过 check（测试强制），在装有 DS 的项目里同样通过。
- 只给 `intent` 时按关键词推荐类型，至少满足：`investor slide deck`→`slides`、`quarterly budget spreadsheet`→`sheets`、`brand color tokens design system`→`design-system`、`animated product intro video`→`motion`。
- 支持 DS 的类型：design、slides、page、data、motion（page 的 `supportsDesignSystem` 改为 true）。DS 产物尚未 generate（无 `project/tokens.css`）时，创建照常成功但不安装，诊断给 warning `ds.not_generated`。
- 新诊断码：`page.local_storage`（warning，page 声明 `local-storage` 能力）；`ds.default_unavailable`（warning，项目默认 DS 已删除、不存在或不是 design-system 类型，创建照常成功但不安装）；raw color 仍为 `ds.raw_color`，缺失资源仍为 `design.missing_asset`（所有 HTML 入口通用）。
- 诊断总是针对写入产生的那个版本号计算（不是"当前工作树"），并发写入下也不会张冠李戴。
- `DSStatus.latestVersion` = DS 产物当前版本号；`outdated = installedVersion < latestVersion`。

## 13. 迁移（v1 → v2）

daemon 启动时自动执行（也可 `studio migrate` 手动），依据 `PRAGMA user_version` 与 `artifacts` 表是否有 `project_id` 判定：

1. `VACUUM INTO <home>/backups/studio-v1-<时间戳>.db`。
2. 在一个事务内：建新表 → 插入默认项目 `default` → 对每个旧产物：遍历其 `root_dir`（跳过符号链接并记入报告）、文件入 blob、插入 v1（`kind=migrate, actor=system, token=system, message="Imported from Agent Studio v1"`）→ 旧评论迁入（`version_number=1`，author 为 `user`/`You` 时 `actor=user`，否则 `agent`）→ 用 SQLite 官方"建新表-复制-删旧-改名"方式替换 `artifacts`/`comments` → `user_version=2`。
3. 工作树：`root_dir` 已是 `<home>/artifacts/<id>` 时原地保留（零拷贝，`materialized_version=1`）；否则物化到标准位置，原目录不动。
4. 旧 `root_dir` 不存在：仍建 v1（0 文件），在报告里列出。
5. 不导入的普通文件一律**隔离而不删除**：v1 崩溃残留的临时文件（任意深度、基名匹配 `.studio-write-*`、`.studio-mcp-*`、`.studio-tmp-*`、`.studio-stage-*`、`.studio-frame-*`），不满足 §5.3 `ValidatePath` 的路径（冒号、反斜杠、控制字符、超深、顶层 `.studio*` 等），以及与已导入路径冲突的文件（NFC+casefold 同键、文件/目录冲突）。这些文件在**提交迁移事务之前**逐字节复制（并 fsync）到 `<home>/migrations/v2-quarantine/<artifactId>/<原相对路径>`；复制失败就中止迁移，库保持 v1，原文件不动。重跑迁移时允许覆盖同名隔离副本。事务提交后再把原文件从工作树删除；删除失败时 `materialized_version` 不置为 1，由启动时的 RepairAll 重建（此时副本已经安全）。每个文件在 `errors[]` 记一条 `{artifactId, path, reason, quarantinedTo}`，`quarantinedTo` 是隔离副本的绝对路径。FIFO、socket 等非普通文件不复制，只记 `reason`。迁移完成后工作树必须严格等于 v1 清单。
6. 写 `<home>/migrations/v2-report.json`：`{artifacts, files, bytes, skippedSymlinks[], missingRoots[], errors[]}`。
7. 失败时事务回滚，库保持 v1；已写 blob 由 GC 回收。降级不支持，按备份恢复。

## 14. 风险与残留

| 风险 | 处置 |
|---|---|
| 工作台自动保存产生大量版本 | blob 去重只增量存储；历史 UI 折叠；GC 不删历史版本。后续可加"会话合并"但不改写已有版本 |
| 工作台写入暂不带乐观锁（编辑器不改造） | 本轮工作台写入为最后写入者胜，但每次写入都有版本可回滚；agent 写入强制 base_version |
| 产物不能用 localStorage/同源嵌套 iframe | 文档说明 + check warning |
| remote 模式服务端 Chromium 执行 agent 编写的 JS（SSRF 面）、taste 访问任意 URL | 只有持 token 者能写；文档提示把服务器放在无敏感内网的环境；后续可加请求拦截 |
| 同主机不同端口的 content origin | 允许但告警；CSP sandbox + Origin 拒绝 + content router 不读 cookie 兜底 |
| 一次性登录链接出现在 agent 记录里 | 120 秒单次有效；只在 `mode=none` 时返回 |
| 反向代理改写 Host | 文档要求保留 Host；否则 421 |
| Windows 文件锁 / 原子 rename 语义 | 使用 `golang.org/x/sys/windows`；CI 只跑 macOS/Linux，Windows 作为残留风险 |

## 15. 切片计划

每片：独立委派、独立验收脚本 `scripts/acceptance/sN-*.sh`（主线程编写，子任务不得修改）、`./scripts/verify.sh` 全绿。

| 片 | 内容 | 依赖 |
|---|---|---|
| S1 | 数据模型 + blob + versioning.Commit + v1 迁移 + 所有现有写入改走 Commit | — |
| S2 | 鉴权（token/会话/Origin/Host）+ content origin 隔离 + 签名 content URL + bridge + 编辑器去同源依赖 | S1 |
| S3 | publish / edit / read / versions / diff / rollback / blobs / projects / 软删除 HTTP API + 乐观锁 | S2 |
| S4 | Streamable HTTP MCP + 新工具 + stdio 薄客户端 + CLI 改 HTTP 客户端 + 移除直连 db 与兜底 | S3 |
| S5 | 工作台：项目→产物→画布、版本历史面板、diff、回滚、登录页 | S3（可与 S4 并行，worktree 隔离） |
| S6 | presenter：跟随视图、自动开浏览器、activity | S4、S5 |
| S7 | quickstart 指南 + instructions + DS 一等公民（项目默认 DS、DS 版本、outdated/同步）+ check 覆盖扩展 | S4（可与 S6 并行） |
| S8 | remote 模式完善 + Dockerfile + internal render listener + 空闲退出 + daemon 锁 + gc/stop | S6、S7 |
| S9 | 端到端验收 + README 中英文更新 | 全部 |

## 16. 范围边界

- MCP 工具命名已定为 `studio_*`（9.2）。
- 实际部署到哪台服务器、主机名与证书、是否接入外部 MCP 网关，均不属于本项目迭代范围；本仓库只交付可部署的二进制、`serve --mode remote` 配置与 Dockerfile 及其文档。
