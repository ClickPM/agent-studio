# Artifact Studio 设计稿

Web 工作台（控制面板）的界面重设计稿：中文界面，产品更名为 **Artifact Studio**，视觉参考 Magpie。
线上画布：<https://claude.ai/artifact/M6VYxckVSgshwRuPsQzcVp>（本目录是它的本地副本）。

> 这里只有设计稿，`web/` 里的代码还没按它改。示例数据（项目名、人名、时间）都是虚构的；诊断码（`ds.raw_color`、`baseline.img_alt`、`ds.not_generated`）、`studio token create` 和 `/s/` 分享路径都取自现有代码。

## 目录

| 路径 | 内容 |
|---|---|
| `canvas/` | 画布源文件：`canvas.json`（页面、画板位置、标注）+ 每个画板一个 `.dc.html`，和线上版本逐字节一致，图片仍以 `/_blob/<id>` 引用 |
| `assets/` | 生成的品牌标 `brand-mark.png`（256px）和 9 个类型图标 `types/type-*.png`（96px，透明底单色，用作 CSS mask）；`manifest.json` 把 blob id 对应到文件 |
| `renders/` | 12 个画板的 2x PNG |
| `preview/` | 静态 HTML 预览，图片已内联，直接用浏览器打开 `preview/index.html` 即可 |
| `prompts/` | 图标和品牌标的生成提示词 |
| `tools/` | `build-preview.mjs` 生成 `preview/`，`render.sh` 生成 `renders/` |

## 页面与画板

| 页面 | 画板 | 尺寸 |
|---|---|---|
| 设计规范 | Foundation：品牌、图标、颜色、字体、组件、术语 | 1440×1420 |
| 主框架 | Login 登录 · Main 首页 · Project 项目详情 · Workspace 产物工作区 | 1440×900 |
| 弹窗与抽屉 | NewArtifact 新建产物 | 720×700 |
| | Share 分享 | 720×760 |
| | Export 导出 | 720×640 |
| | Drawers 评论 / 合规检查 | 880×900 |
| 分享与状态 | Shared 只读分享页 | 1440×900 |
| | LinkInvalid 链接失效 | 720×480 |
| 编辑器 | Editors：9 类编辑器工具栏 | 1440×1220 |

## 设计令牌

前缀由 `--studio-*` 改为 `--as-*`。

| 令牌 | 用途 | 浅色 | 深色 |
|---|---|---|---|
| `--as-bg` | 页面背景 | `#f4f4f6` | `#0f1115` |
| `--as-sidebar` | 侧栏 | `#fafafb` | `#13161c` |
| `--as-surface` | 卡片 | `#ffffff` | `#171a21` |
| `--as-line` | 分隔线 | `#e3e5ea` | `#262a33` |
| `--as-ink` | 主文字 | `#151922` | `#eef1f7` |
| `--as-ink-2` | 次文字 | `#424a58` | `#b8c0cf` |
| `--as-muted` | 辅助文字 | `#626a7a` | `#8a93a3` |
| `--as-accent` | 强调 | `#3563e9` | `#5b8cff` |
| `--as-accent-soft` | 强调浅底 | `#e7ecfb` | `#1d2540` |
| `--as-ok` | 成功 | `#1d8150` | `#34c77b` |
| `--as-warn` | 警告 | `#8a5a07` | `#e5a93c` |
| `--as-err` | 错误 | `#c03535` | `#ef5d5d` |

字体：`-apple-system, "PingFang SC", "Microsoft YaHei", sans-serif`；代码与数字用 `ui-monospace`。侧栏宽 240px。

## 图标与品牌标

由 DMIT 网关的 GPT Image 2.5 生成（提示词见 `prompts/`：`style.txt` 是共用风格，品牌标用的是第二版 `brand2.txt`），再处理成透明底单色图：按亮度取 alpha、深色底反相、自动对比度、裁边留白、缩放。
类型图标在页面上用 mask 着色，颜色来自 `currentColor`：

```css
.ti { background: currentColor; mask-position: center; mask-size: contain; mask-repeat: no-repeat; }
.ti-design { mask-image: url(/_blob/1fc9e778ba21faf0bf336d9622b9624c); }  /* 源文件里另带 -webkit- 前缀 */
```

界面里的小图标（导航、按钮）仍用矢量 SVG。

## 重新生成预览和渲染图

```sh
cd docs/design/artifact-studio
node tools/build-preview.mjs   # canvas/ → preview/
./tools/render.sh              # 先生成 preview/，再用无头 Chromium 输出 renders/*@2x.png
```

`render.sh` 默认使用 Playwright 缓存里的 Chromium，可用 `CHROME=/path/to/chromium` 指定。画板尺寸读自 `canvas/canvas.json`。
改了 `canvas/` 之后，需要把改动同步回线上画布（反过来也一样），两边才能保持一致。
