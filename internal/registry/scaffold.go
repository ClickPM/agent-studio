package registry

import (
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strings"

	"github.com/artifact-studio/studio/internal/types"
)

// Scaffold creates a new artifact on disk. Existing files are never overwritten:
// callers must choose a fresh root or remove the artifact explicitly first.
func Scaffold(typeID types.ArtifactTypeID, rootDir, title string) error {
	return NewRegistry().scaffold(typeID, rootDir, title)
}

// Scaffold creates an artifact using the receiver's type catalogue.
func (r *Registry) Scaffold(typeID types.ArtifactTypeID, rootDir, title string) error {
	return r.scaffold(typeID, rootDir, title)
}

func (r *Registry) scaffold(typeID types.ArtifactTypeID, rootDir, title string) error {
	spec, ok := r.Get(typeID)
	if !ok {
		return fmt.Errorf("registry: unknown artifact type %q", typeID)
	}
	if strings.TrimSpace(rootDir) == "" {
		return fmt.Errorf("registry: artifact root is empty")
	}
	if strings.TrimSpace(title) == "" {
		title = "Untitled " + spec.Name
	}
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		return fmt.Errorf("registry: create artifact root: %w", err)
	}
	if spec.Custom {
		return r.scaffoldCustom(spec, rootDir, title)
	}

	files := scaffoldFiles(typeID, title, spec)
	// Validate the complete set before writing anything so a collision in a
	// later file cannot leave a half-scaffolded artifact.
	for _, file := range files {
		if !safeRelativePath(file.path) {
			return fmt.Errorf("registry: unsafe scaffold path %q", file.path)
		}
		if _, err := os.Lstat(filepath.Join(rootDir, filepath.FromSlash(file.path))); err == nil {
			return fmt.Errorf("registry: %s already exists", file.path)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("registry: inspect %s: %w", file.path, err)
		}
	}
	for _, file := range files {
		if err := writeNewFile(rootDir, file.path, file.data); err != nil {
			return err
		}
	}
	return nil
}

type scaffoldFile struct {
	path string
	data []byte
}

func scaffoldFiles(id types.ArtifactTypeID, title string, spec *types.TypeSpec) []scaffoldFile {
	switch id {
	case types.TypeDesign:
		return []scaffoldFile{
			{"project/canvas.json", jsonBytes(map[string]any{
				"version": 1, "name": title, "width": spec.DefaultWidth, "height": spec.DefaultHeight,
				"artboards": []any{map[string]any{"id": "home", "name": "Home", "width": spec.DefaultWidth, "height": spec.DefaultHeight, "file": "home.dc.html"}},
			})},
			{"project/support.js", []byte(supportJS)},
			{"project/home.dc.html", []byte(designHTML(title))},
		}
	case types.TypeDesignSystem:
		return []scaffoldFile{
			{"project/design-system.json", jsonBytes(map[string]any{"version": 1, "id": "design-system", "name": title, "tokens": "tokens.json", "status": "ready"})},
			{"project/tokens.json", jsonBytes(starterTokens(title))},
		}
	case types.TypeSlides:
		return []scaffoldFile{
			{"project/deck.json", jsonBytes(map[string]any{
				"version": 1, "name": title, "width": spec.DefaultWidth, "height": spec.DefaultHeight,
				"slides": []any{map[string]any{"id": "slide-01", "title": title, "file": "slides/slide-01.dc.html"}},
			})},
			{"project/support.js", []byte(supportJS)},
			{"project/slides/slide-01.dc.html", []byte(slideHTML(title))},
		}
	case types.TypeWhiteboard:
		return []scaffoldFile{
			{"db/board/meta.json", jsonBytes(map[string]any{"version": 1, "name": title, "width": spec.DefaultWidth, "height": spec.DefaultHeight})},
			{"db/board/items.json", jsonBytes(map[string]any{"version": 1, "items": []any{}})},
		}
	case types.TypeDocs:
		return []scaffoldFile{
			{"doc/doc.json", jsonBytes(map[string]any{"version": 1, "name": title, "activeTab": "main", "tabs": []any{"main"}})},
			{"doc/tabs/main.json", jsonBytes(map[string]any{
				"version": 1, "id": "main", "name": "Main",
				"content": map[string]any{"type": "doc", "content": []any{
					map[string]any{"type": "heading", "attrs": map[string]any{"level": 1}, "content": []any{map[string]any{"type": "text", "text": title}}},
					map[string]any{"type": "paragraph", "content": []any{map[string]any{"type": "text", "text": "Start writing here."}}},
				}},
			})},
		}
	case types.TypeSheets:
		return []scaffoldFile{
			{"sheet/sheet.json", jsonBytes(map[string]any{
				"version": 1, "name": title,
				"sheets": []any{map[string]any{"id": "sheet-01", "name": "Sheet 1"}},
				"cells": map[string]any{
					"A1": map[string]any{"value": "Item"}, "B1": map[string]any{"value": "Price"}, "C1": map[string]any{"value": "Quantity"}, "D1": map[string]any{"value": "Total"},
					"A2": map[string]any{"value": "Notebook"}, "B2": map[string]any{"value": 12.5}, "C2": map[string]any{"value": 3}, "D2": map[string]any{"value": "=B2*C2", "formula": "B2*C2"},
					"A3": map[string]any{"value": "Pen"}, "B3": map[string]any{"value": 2.25}, "C3": map[string]any{"value": 4}, "D3": map[string]any{"value": "=B3*C3", "formula": "B3*C3"},
					"D4": map[string]any{"value": "=SUM(D2:D3)", "formula": "SUM(D2:D3)"},
				},
			})},
		}
	case types.TypeData:
		return []scaffoldFile{
			{"db/dash/meta.json", jsonBytes(map[string]any{"version": 1, "name": title, "datasets": []any{"sample"}, "refresh": "manual"})},
			{"db/dash/datasets/sample.json", jsonBytes(map[string]any{"version": 1, "name": "sample", "provenance": "Starter dataset", "columns": []any{"label", "value"}, "rows": []any{
				map[string]any{"label": "Alpha", "value": 42}, map[string]any{"label": "Beta", "value": 68}, map[string]any{"label": "Gamma", "value": 31},
			}})},
			{"project/dashboard.html", []byte(dashboardHTML(title))},
		}
	case types.TypeMotion:
		return []scaffoldFile{
			{"db/film/meta.json", jsonBytes(map[string]any{"version": 1, "name": title, "width": spec.DefaultWidth, "height": spec.DefaultHeight, "duration": 3, "fps": 30, "scenes": []any{map[string]any{"id": "scene-01", "start": 0, "duration": 3, "file": "scenes/scene-01.html"}}})},
			{"project/scenes/scene-01.html", []byte(sceneHTML(title))},
		}
	case types.TypePage:
		return []scaffoldFile{
			{"index.html", []byte(pageHTML(title))},
			{".artifact.json", jsonBytes(map[string]any{"version": 1, "name": title, "type": "page", "capabilities": []string{"dom", "javascript"}})},
		}
	default:
		return nil
	}
}

func (r *Registry) scaffoldCustom(spec *types.TypeSpec, rootDir, title string) error {
	indexPath := filepath.Join(spec.CustomDir, "index.html")
	index, err := os.ReadFile(indexPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("registry: read custom index: %w", err)
	}
	if len(index) == 0 {
		index = []byte(pageHTML(title))
	}
	files := []scaffoldFile{{"index.html", index}, {".artifact.json", jsonBytes(map[string]any{
		"version": 1, "name": title, "type": string(spec.ID), "capabilities": spec.Capabilities,
	})}}
	if spec.MarkerFile != ".artifact.json" && spec.MarkerFile != "index.html" {
		files = append(files, scaffoldFile{spec.MarkerFile, jsonBytes(map[string]any{"version": 1, "name": title, "type": string(spec.ID)})})
	}
	for _, file := range files {
		if err := writeNewFile(rootDir, file.path, file.data); err != nil {
			return err
		}
	}
	return nil
}

func writeNewFile(root, rel string, data []byte) error {
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("registry: create directory for %s: %w", rel, err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if os.IsExist(err) {
		return fmt.Errorf("registry: %s already exists", rel)
	}
	if err != nil {
		return fmt.Errorf("registry: create %s: %w", rel, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("registry: write %s: %w", rel, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("registry: close %s: %w", rel, err)
	}
	return nil
}

func jsonBytes(v any) []byte {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		panic(err) // all callers pass JSON-compatible literal values
	}
	return append(data, '\n')
}

func starterTokens(name string) map[string]any {
	return map[string]any{
		"name": name, "version": 1,
		"themes": map[string]any{
			"light": map[string]any{
				"colors":     map[string]any{"background": "#ffffff", "foreground": "#171717", "primary": "#155eef", "muted": "#525252", "border": "#d4d4d8"},
				"typography": map[string]any{"fontFamily": "Inter, system-ui, sans-serif", "fontSize": "16px", "fontWeight": 400, "lineHeight": 1.5},
				"spacing":    map[string]any{"xs": "4px", "sm": "8px", "md": "16px", "lg": "24px", "xl": "32px"},
				"radii":      map[string]any{"sm": "4px", "md": "8px", "lg": "16px"},
				"shadows":    map[string]any{"sm": "0 1px 2px rgb(0 0 0 / 0.08)"},
			},
			"dark": map[string]any{
				"colors":     map[string]any{"background": "#0b1220", "foreground": "#f8fafc", "primary": "#93b4ff", "muted": "#a7b0bf", "border": "#334155"},
				"typography": map[string]any{"fontFamily": "Inter, system-ui, sans-serif", "fontSize": "16px", "fontWeight": 400, "lineHeight": 1.5},
				"spacing":    map[string]any{"xs": "4px", "sm": "8px", "md": "16px", "lg": "24px", "xl": "32px"},
				"radii":      map[string]any{"sm": "4px", "md": "8px", "lg": "16px"},
				"shadows":    map[string]any{"sm": "0 1px 2px rgb(0 0 0 / 0.35)"},
			},
		},
		"contrastPairs": []any{
			map[string]any{"name": "body", "theme": "light", "foreground": "colors.foreground", "background": "colors.background", "size": "normal"},
			map[string]any{"name": "primary", "theme": "light", "foreground": "#ffffff", "background": "colors.primary", "size": "normal"},
			map[string]any{"name": "body", "theme": "dark", "foreground": "colors.foreground", "background": "colors.background", "size": "normal"},
			map[string]any{"name": "primary", "theme": "dark", "foreground": "colors.background", "background": "colors.primary", "size": "normal"},
		},
	}
}

func designHTML(title string) string {
	return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>` + html.EscapeString(title) + `</title>
  <link rel="stylesheet" href="./tokens.css">
  <script src="./support.js"></script>
</head>
<body>
  <x-dc>
    <main class="canvas">
      <section class="hero" data-artboard="home">
        <p class="eyebrow">Artifact Studio</p>
        <h1>{{ title }}</h1>
        <p class="lede">A clean starting point for your next idea.</p>
        <button type="button" data-goto="details">Get started</button>
      </section>
      <section class="details" data-artboard="details" hidden>
        <h2>Details</h2>
        <p>Edit this component without rewriting unrelated bytes.</p>
      </section>
    </main>
  </x-dc>
  <script type="text/x-dc" data-dc-script data-props='{"title":"` + html.EscapeString(title) + `"}'></script>
  <style>
    :root { color-scheme: light dark; font-family: var(--font-family); background: var(--color-background); color: var(--color-foreground); }
    * { box-sizing: border-box; }
    body { margin: 0; min-height: 100dvh; }
    .canvas { max-width: 72rem; margin: 0 auto; padding: var(--spacing-xl); }
    .hero { min-height: 70dvh; display: grid; align-content: center; gap: var(--spacing-md); }
    h1 { font-size: clamp(2.5rem, 7vw, 5rem); line-height: 1.02; margin: 0; letter-spacing: -0.045em; }
    .eyebrow { color: var(--color-primary); font-weight: 650; margin: 0; }
    .lede { max-width: 38rem; color: var(--color-muted); font-size: 1.15rem; }
    button { justify-self: start; border: 0; border-radius: var(--radius-md); background: var(--color-primary); color: var(--color-background); padding: var(--spacing-sm) var(--spacing-lg); font: inherit; font-weight: 650; cursor: pointer; }
    [hidden] { display: none; }
  </style>
</body>
</html>
`
}

func slideHTML(title string) string {
	return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>` + html.EscapeString(title) + `</title>
  <link rel="stylesheet" href="../tokens.css">
  <script src="../support.js"></script>
</head>
<body>
  <x-dc>
    <main class="slide">
      <p class="kicker">Presentation</p>
      <h1>{{ title }}</h1>
      <p class="subtitle">A focused story, one slide at a time.</p>
    </main>
  </x-dc>
  <script type="text/x-dc" data-dc-script data-props='{"title":"` + html.EscapeString(title) + `"}'></script>
  <style>
    :root { font-family: var(--font-family); background: var(--color-background); color: var(--color-foreground); }
    * { box-sizing: border-box; }
    body { margin: 0; min-height: 100dvh; }
    .slide { min-height: 100dvh; padding: 8vw; display: grid; align-content: center; gap: 3vh; }
    h1 { margin: 0; max-width: 12ch; font-size: clamp(3rem, 8vw, 7rem); line-height: 0.98; letter-spacing: -0.05em; }
    .kicker { color: var(--color-primary); font-weight: 700; }
    .subtitle { color: var(--color-muted); font-size: clamp(1.1rem, 2.5vw, 2rem); }
  </style>
</body>
</html>
`
}

func dashboardHTML(title string) string {
	return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>` + html.EscapeString(title) + `</title>
  <link rel="stylesheet" href="./tokens.css">
  <style>
    :root { font-family: var(--font-family, system-ui, sans-serif); color: var(--color-foreground, CanvasText); background: var(--color-background, Canvas); }
    * { box-sizing: border-box; }
    body { margin: 0; padding: clamp(1.5rem, 4vw, 3rem); }
    main { max-width: 68rem; margin: auto; }
    .metric { border: 1px solid var(--color-border, currentColor); border-radius: var(--radius-md, 0.75rem); padding: var(--spacing-lg, 1.5rem); background: var(--color-background, Canvas); }
    strong { display: block; font-size: 2.5rem; margin-top: var(--spacing-sm, 0.75rem); color: var(--color-primary, AccentColor); }
  </style>
</head>
<body>
  <main>
    <h1>` + html.EscapeString(title) + `</h1>
    <p>Connect this dashboard to <code>db/dash/datasets/sample.json</code>.</p>
    <section class="metric" aria-label="Sample total"><span>Sample total</span><strong>141</strong></section>
  </main>
  <script type="module">
    const response = await fetch('../db/dash/datasets/sample.json');
    const data = await response.json();
    document.querySelector('strong').textContent = data.rows.reduce((sum, row) => sum + row.value, 0);
  </script>
</body>
</html>
`
}

func sceneHTML(title string) string {
	return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>` + html.EscapeString(title) + `</title>
  <link rel="stylesheet" href="../tokens.css">
  <style>
    :root { font-family: var(--font-family, system-ui, sans-serif); background: var(--color-background, Canvas); color: var(--color-foreground, CanvasText); }
    * { box-sizing: border-box; }
    body { margin: 0; min-height: 100dvh; display: grid; place-items: center; overflow: hidden; }
    main { text-align: center; padding: var(--spacing-xl, 2rem); }
    h1 { font-size: clamp(2.5rem, 8vw, 7rem); margin: 0 0 1rem; }
    .bar { width: min(32rem, 70vw); height: 0.35rem; margin: auto; border-radius: 999px; background: var(--color-border, currentColor); overflow: hidden; }
    .bar span { display: block; width: 100%; height: 100%; background: var(--color-primary, AccentColor); transform-origin: left; transform: scaleX(0); }
  </style>
</head>
<body>
  <main><h1>` + html.EscapeString(title) + `</h1><div class="bar"><span></span></div></main>
  <script>
    window.__STUDIO_TIME__ = 0;
    window.__STUDIO_SET_TIME__ = (seconds) => {
      window.__STUDIO_TIME__ = seconds;
      const duration = Math.max(0.001, Number(document.body.dataset.duration) || 3);
      const progress = Math.max(0, Math.min(1, seconds / duration));
      document.querySelector('.bar span').style.transform = 'scaleX(' + progress + ')';
      document.querySelector('h1').style.opacity = String(Math.min(1, progress * 3));
    };
    window.__STUDIO_SET_TIME__(0);
  </script>
</body>
</html>
`
}

func pageHTML(title string) string {
	return `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>` + html.EscapeString(title) + `</title>
  <link rel="stylesheet" href="project/tokens.css">
  <style>
    :root { font-family: var(--font-family, system-ui, sans-serif); color: var(--color-foreground, CanvasText); background: var(--color-background, Canvas); }
    * { box-sizing: border-box; }
    body { margin: 0; min-height: 100dvh; display: grid; place-items: center; padding: var(--spacing-xl, 2rem); }
    main { max-width: 42rem; }
    h1 { font-size: clamp(2.25rem, 7vw, 4.5rem); line-height: 1; letter-spacing: -0.04em; }
    p { color: var(--color-muted, GrayText); line-height: 1.6; }
  </style>
</head>
<body>
  <main><h1>` + html.EscapeString(title) + `</h1><p>A standalone page with explicitly declared capabilities.</p></main>
  <script>
    document.documentElement.dataset.ready = 'true';
  </script>
</body>
</html>
`
}

// supportJS is a deliberately small, dependency-free runtime for the .dc.html
// subset. Interpolation resolves only dotted paths/literals; it never evals.
const supportJS = `(() => {
  'use strict';
  const literal = (expr) => {
    if (expr === 'true') return true;
    if (expr === 'false') return false;
    if (expr === 'null') return null;
    if (expr === 'undefined') return undefined;
    if ((expr.startsWith('"') && expr.endsWith('"')) || (expr.startsWith("'") && expr.endsWith("'"))) {
      try { return JSON.parse(expr.startsWith("'") ? '"' + expr.slice(1, -1).replace(/"/g, '\\"') + '"' : expr); } catch { return expr.slice(1, -1); }
    }
    if (/^-?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?$/i.test(expr)) return Number(expr);
    return undefined;
  };
  const resolve = (expr, props) => {
    if (/^[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)*$/.test(expr)) {
      return expr.split('.').reduce((value, key) => value == null ? undefined : value[key], props);
    }
    return literal(expr);
  };
  const render = (root, props) => {
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
    const nodes = [];
    while (walker.nextNode()) nodes.push(walker.currentNode);
    for (const node of nodes) {
      node.textContent = node.textContent.replace(/\{\{\s*([^{}]*?)\s*\}\}/g, (_, expr) => {
        const value = resolve(expr.trim(), props);
        return value == null ? '' : String(value);
      });
    }
  };
  const parseProps = (node) => {
    try {
      const value = JSON.parse(node.getAttribute('data-props') || '{}');
      return value && typeof value === 'object' && !Array.isArray(value) ? value : {};
    } catch {
      return {};
    }
  };
  const collectProps = () => {
    let props = {};
    document.querySelectorAll('x-dc[data-props]').forEach((node) => {
      props = Object.assign(props, parseProps(node));
    });
    document.querySelectorAll('script[type="text/x-dc"][data-dc-script]').forEach((node) => {
      props = Object.assign(props, parseProps(node));
    });
    return props;
  };
  class DesignComponent extends HTMLElement {
    connectedCallback() {
      if (this.dataset.ready) return;
      if (!this.dataset.dcBound) {
        this.dataset.dcBound = 'true';
        this.addEventListener('click', (event) => {
          const target = event.target instanceof Element ? event.target.closest('[data-goto]') : null;
          if (!target) return;
          const slug = target.getAttribute('data-goto');
          this.querySelectorAll('[data-artboard]').forEach((node) => { node.hidden = node.dataset.artboard !== slug; });
        });
      }
      const run = () => {
        if (this.dataset.ready) return;
        render(this, collectProps());
        this.dataset.ready = 'true';
      };
      if (document.readyState === 'loading') {
        if (this.dataset.dcQueued) return;
        this.dataset.dcQueued = 'true';
        document.addEventListener('DOMContentLoaded', run, { once: true });
      } else {
        run();
      }
    }
  }
  if (!customElements.get('x-dc')) customElements.define('x-dc', DesignComponent);
})();
`
