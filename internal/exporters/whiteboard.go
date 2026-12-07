package exporters

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type boardDocument struct {
	Width  float64     `json:"width"`
	Height float64     `json:"height"`
	Items  []boardItem `json:"items"`
}

type boardItem struct {
	ID              string          `json:"id"`
	Type            string          `json:"type"`
	Name            string          `json:"name"`
	X               float64         `json:"x"`
	Y               float64         `json:"y"`
	Width           float64         `json:"width"`
	Height          float64         `json:"height"`
	CX              float64         `json:"cx"`
	CY              float64         `json:"cy"`
	RX              float64         `json:"rx"`
	RY              float64         `json:"ry"`
	X1              float64         `json:"x1"`
	Y1              float64         `json:"y1"`
	X2              float64         `json:"x2"`
	Y2              float64         `json:"y2"`
	Rotation        float64         `json:"rotation"`
	Opacity         float64         `json:"opacity"`
	Fill            string          `json:"fill"`
	Stroke          string          `json:"stroke"`
	StrokeWidth     float64         `json:"strokeWidth"`
	Text            string          `json:"text"`
	FontSize        float64         `json:"fontSize"`
	FontFamily      string          `json:"fontFamily"`
	Color           string          `json:"color"`
	Points          json.RawMessage `json:"points"`
	Href            string          `json:"href"`
	BackgroundColor string          `json:"backgroundColor"`
	StrokeColor     string          `json:"strokeColor"`
	TextColor       string          `json:"textColor"`
}

type boardPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

func (m *Manager) exportWhiteboard(ctx context.Context, req ExportRequest, outputPath string) error {
	switch req.Format {
	case "svg":
		return exportWhiteboardSVG(req.RootDir, outputPath)
	case "png":
		return m.exportWhiteboardPNG(ctx, req, outputPath)
	case "zip":
		return zipDirectory(ctx, req.RootDir, outputPath)
	default:
		return fmt.Errorf("export: whiteboard does not support format %q", req.Format)
	}
}

func loadBoard(root string) (boardDocument, []boardPoint, error) {
	var board boardDocument
	path := filepath.Join(root, "db", "board", "items.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return board, nil, fmt.Errorf("export: read board items: %w", err)
	}
	trimmed := strings.TrimSpace(string(data))
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal(data, &board.Items); err != nil {
			return board, nil, fmt.Errorf("export: parse board items: %w", err)
		}
	} else if err := json.Unmarshal(data, &board); err != nil {
		return board, nil, fmt.Errorf("export: parse board items: %w", err)
	}
	if board.Width == 0 || board.Height == 0 {
		var meta struct {
			Width  float64 `json:"width"`
			Height float64 `json:"height"`
		}
		if readJSON(filepath.Join(root, "db", "board", "meta.json"), &meta) == nil {
			if board.Width == 0 {
				board.Width = meta.Width
			}
			if board.Height == 0 {
				board.Height = meta.Height
			}
		}
	}
	allPoints, _ := parseBoardPoints(board.Items)
	return board, allPoints, nil
}

func exportWhiteboardSVG(root, outputPath string) error {
	svg, _, _, err := buildWhiteboardSVG(root)
	if err != nil {
		return err
	}
	return writeAtomic(outputPath, []byte(svg), 0o644)
}

// whiteboardPNGMaxSide caps the longer side of a PNG whose size was not given.
const whiteboardPNGMaxSide = 2400.0

// exportWhiteboardPNG rasterizes the same vector rendering as the SVG export.
// Boards are stored as JSON with no HTML entry point in the artifact, so the
// browser renders a page that inlines the generated SVG.
func (m *Manager) exportWhiteboardPNG(ctx context.Context, req ExportRequest, outputPath string) error {
	svg, svgWidth, svgHeight, err := buildWhiteboardSVG(req.RootDir)
	if err != nil {
		return err
	}
	width, height := whiteboardPNGSize(req.Width, req.Height, svgWidth, svgHeight)
	inline := strings.TrimSpace(svg)
	if strings.HasPrefix(inline, "<?xml") {
		if end := strings.Index(inline, "?>"); end >= 0 {
			inline = strings.TrimSpace(inline[end+2:])
		}
	}
	// Board images are already inlined as data: URIs, so the page needs no
	// other loads at all.
	page := "<!doctype html><html><head>" + cspMeta("default-src 'none'; img-src data:; style-src 'unsafe-inline'; base-uri 'none'") + "<meta charset=\"utf-8\"><style>html,body{margin:0;width:100%;height:100%;background:#fff;overflow:hidden}svg{display:block;width:100vw;height:100vh}</style></head><body>" + inline + "</body></html>"
	sized := req
	sized.Width, sized.Height = width, height
	return m.exportBrowserPage(ctx, sized, "board.html", []byte(page), outputPath)
}

// whiteboardPNGSize keeps the board's aspect ratio: an explicit size wins, a
// single explicit side derives the other, and no size scales the board so its
// longer side is at most whiteboardPNGMaxSide.
func whiteboardPNGSize(reqWidth, reqHeight int, svgWidth, svgHeight float64) (int, int) {
	svgWidth = math.Max(svgWidth, 1)
	svgHeight = math.Max(svgHeight, 1)
	switch {
	case reqWidth > 0 && reqHeight > 0:
		return reqWidth, reqHeight
	case reqWidth > 0:
		return reqWidth, max(1, int(math.Round(float64(reqWidth)*svgHeight/svgWidth)))
	case reqHeight > 0:
		return max(1, int(math.Round(float64(reqHeight)*svgWidth/svgHeight))), reqHeight
	}
	scale := math.Min(1, whiteboardPNGMaxSide/math.Max(svgWidth, svgHeight))
	return max(1, int(math.Round(svgWidth*scale))), max(1, int(math.Round(svgHeight*scale)))
}

// buildWhiteboardSVG renders the board as an SVG document and returns it with
// its intrinsic width and height.
func buildWhiteboardSVG(root string) (string, float64, float64, error) {
	board, points, err := loadBoard(root)
	if err != nil {
		return "", 0, 0, err
	}
	minX, minY, maxX, maxY := boardBounds(board, points)
	padding := 24.0
	if board.Width <= 0 || board.Height <= 0 {
		minX -= padding
		minY -= padding
		maxX += padding
		maxY += padding
	}
	width := math.Max(maxX-minX, 1)
	height := math.Max(maxY-minY, 1)

	var b strings.Builder
	fmt.Fprintf(&b, "<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>\n<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"%s %s %s %s\" width=\"%s\" height=\"%s\" role=\"img\" aria-label=\"Whiteboard export\">\n", num(minX), num(minY), num(width), num(height), num(width), num(height))
	b.WriteString(`<defs><marker id="arrowhead" markerWidth="12" markerHeight="12" refX="10" refY="6" orient="auto-start-reverse" markerUnits="userSpaceOnUse"><path d="M 0 0 L 12 6 L 0 12 z" fill="context-stroke"/></marker><filter id="sticky-shadow" x="-20%" y="-20%" width="140%" height="140%"><feDropShadow dx="0" dy="3" stdDeviation="3" flood-color="#0f172a" flood-opacity=".18"/></filter></defs>`)
	b.WriteByte('\n')
	for _, item := range board.Items {
		b.WriteString(renderBoardItem(root, item))
		b.WriteByte('\n')
	}
	b.WriteString("</svg>\n")
	return b.String(), width, height, nil
}

func renderBoardItem(root string, item boardItem) string {
	var b strings.Builder
	opacity := item.Opacity
	if opacity == 0 {
		opacity = 1
	}
	fmt.Fprintf(&b, `<g id="%s" opacity="%s"`, xmlEscape(item.ID), num(opacity))
	if item.Rotation != 0 {
		cx, cy := item.X+item.Width/2, item.Y+item.Height/2
		fmt.Fprintf(&b, ` transform="rotate(%s %s %s)"`, num(item.Rotation), num(cx), num(cy))
	}
	b.WriteString(">")

	fill := firstNonEmpty(item.Fill, item.BackgroundColor)
	stroke := firstNonEmpty(item.Stroke, item.StrokeColor, "#334155")
	strokeWidth := item.StrokeWidth
	if strokeWidth <= 0 {
		strokeWidth = 2
	}
	common := fmt.Sprintf(`stroke="%s" stroke-width="%s" stroke-linecap="round" stroke-linejoin="round"`, xmlEscape(stroke), num(strokeWidth))

	switch strings.ToLower(item.Type) {
	case "rect", "rectangle":
		if fill == "" {
			fill = "none"
		}
		fmt.Fprintf(&b, `<rect x="%s" y="%s" width="%s" height="%s" rx="8" fill="%s" %s/>`, num(item.X), num(item.Y), num(math.Max(item.Width, 0)), num(math.Max(item.Height, 0)), xmlEscape(fill), common)
	case "ellipse":
		cx, cy, rx, ry := ellipseGeometry(item)
		if fill == "" {
			fill = "none"
		}
		fmt.Fprintf(&b, `<ellipse cx="%s" cy="%s" rx="%s" ry="%s" fill="%s" %s/>`, num(cx), num(cy), num(rx), num(ry), xmlEscape(fill), common)
	case "polygon":
		points, _ := parseBoardPoints([]boardItem{item})
		if fill == "" {
			fill = "none"
		}
		fmt.Fprintf(&b, `<polygon points="%s" fill="%s" %s/>`, pointsAttribute(points), xmlEscape(fill), common)
	case "line":
		x1, y1, x2, y2 := lineGeometry(item)
		fmt.Fprintf(&b, `<line x1="%s" y1="%s" x2="%s" y2="%s" fill="none" %s/>`, num(x1), num(y1), num(x2), num(y2), common)
	case "arrow":
		x1, y1, x2, y2 := lineGeometry(item)
		fmt.Fprintf(&b, `<line x1="%s" y1="%s" x2="%s" y2="%s" fill="none" %s marker-end="url(#arrowhead)"/>`, num(x1), num(y1), num(x2), num(y2), common)
	case "freehand", "draw":
		points, _ := parseBoardPoints([]boardItem{item})
		fmt.Fprintf(&b, `<path d="%s" fill="none" %s/>`, freehandPath(points), common)
	case "sticky", "sticky-note", "note":
		if fill == "" {
			fill = "#FEF08A"
		}
		fmt.Fprintf(&b, `<rect x="%s" y="%s" width="%s" height="%s" rx="5" fill="%s" stroke="%s" stroke-width="%s" filter="url(#sticky-shadow)"/>`, num(item.X), num(item.Y), num(math.Max(item.Width, 1)), num(math.Max(item.Height, 1)), xmlEscape(fill), xmlEscape("#CA8A04"), num(strokeWidth))
		writeWrappedText(&b, item, item.X+14, item.Y+item.FontSizeOr(18)+8, item.Width-28, firstNonEmpty(item.TextColor, item.Color, "#422006"))
	case "text", "label":
		color := firstNonEmpty(item.TextColor, item.Color, item.Fill, "#172033")
		writeWrappedText(&b, item, item.X, item.Y+item.FontSizeOr(18), item.Width, color)
	case "frame":
		fmt.Fprintf(&b, `<rect x="%s" y="%s" width="%s" height="%s" rx="4" fill="none" stroke="%s" stroke-width="%s" stroke-dasharray="8 6"/>`, num(item.X), num(item.Y), num(math.Max(item.Width, 0)), num(math.Max(item.Height, 0)), xmlEscape(firstNonEmpty(stroke, "#94A3B8")), num(strokeWidth))
		if item.Name != "" || item.Text != "" {
			label := firstNonEmpty(item.Name, item.Text)
			fmt.Fprintf(&b, `<text x="%s" y="%s" font-family="%s" font-size="13" fill="#64748b">%s</text>`, num(item.X), num(item.Y-8), xmlEscape(firstNonEmpty(item.FontFamily, "Inter, sans-serif")), xmlEscape(label))
		}
	case "image":
		if href := firstNonEmpty(item.Href); href != "" {
			if path, ok := resolveLocalAsset(root, root, href); ok {
				if data, err := os.ReadFile(path); err == nil {
					fmt.Fprintf(&b, `<image x="%s" y="%s" width="%s" height="%s" href="%s" preserveAspectRatio="xMidYMid meet"/>`, num(item.X), num(item.Y), num(item.Width), num(item.Height), xmlEscape(dataURI(path, data)))
				}
			} else if strings.HasPrefix(href, "data:") {
				fmt.Fprintf(&b, `<image x="%s" y="%s" width="%s" height="%s" href="%s" preserveAspectRatio="xMidYMid meet"/>`, num(item.X), num(item.Y), num(item.Width), num(item.Height), xmlEscape(href))
			}
		}
	}
	b.WriteString("</g>")
	return b.String()
}

func (item boardItem) FontSizeOr(fallback float64) float64 {
	if item.FontSize > 0 {
		return item.FontSize
	}
	return fallback
}

func writeWrappedText(b *strings.Builder, item boardItem, x, y, width float64, color string) {
	fontSize := item.FontSizeOr(18)
	family := firstNonEmpty(item.FontFamily, "Inter, ui-sans-serif, system-ui, sans-serif")
	lines := wrapBoardText(item.Text, width, fontSize)
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(b, `<text x="%s" y="%s" font-family="%s" font-size="%s" fill="%s" xml:space="preserve">`, num(x), num(y), xmlEscape(family), num(fontSize), xmlEscape(color))
	for index, line := range lines {
		dy := 0.0
		if index > 0 {
			dy = fontSize * 1.35
		}
		fmt.Fprintf(b, `<tspan x="%s" dy="%s">%s</tspan>`, num(x), num(dy), xmlEscape(line))
	}
	b.WriteString("</text>")
}

func wrapBoardText(text string, width, fontSize float64) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	maxWidth := width
	if maxWidth <= 0 {
		maxWidth = 240
	}
	maxUnits := math.Max(4, maxWidth/(fontSize*0.56))
	var lines []string
	for _, paragraph := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if paragraph == "" {
			lines = append(lines, "")
			continue
		}
		units := 0.0
		start := 0
		for index, r := range paragraph {
			runeWidth := 1.0
			if r > 0x2E80 {
				runeWidth = 2.0
			}
			if units+runeWidth > maxUnits && index > start {
				lines = append(lines, strings.TrimSpace(paragraph[start:index]))
				start = index
				units = 0
			}
			units += runeWidth
		}
		lines = append(lines, strings.TrimSpace(paragraph[start:]))
	}
	return lines
}

func parseBoardPoints(items []boardItem) ([]boardPoint, error) {
	var all []boardPoint
	for _, item := range items {
		points, err := parsePoints(item.Points)
		if err != nil {
			return nil, err
		}
		if len(points) == 0 && (item.X1 != 0 || item.Y1 != 0 || item.X2 != 0 || item.Y2 != 0) {
			points = []boardPoint{{X: item.X1, Y: item.Y1}, {X: item.X2, Y: item.Y2}}
		}
		if len(points) == 0 && (item.Type == "polygon" || item.Type == "freehand" || item.Type == "arrow" || item.Type == "line") {
			points = []boardPoint{{X: item.X, Y: item.Y}, {X: item.X + item.Width, Y: item.Y + item.Height}}
		}
		all = append(all, points...)
	}
	return all, nil
}

func parsePoints(raw json.RawMessage) ([]boardPoint, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var objects []boardPoint
	if json.Unmarshal(raw, &objects) == nil && len(objects) > 0 {
		return objects, nil
	}
	var values []any
	if err := json.Unmarshal(raw, &values); err != nil {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			return parsePointString(text), nil
		}
		return nil, err
	}
	points := make([]boardPoint, 0, len(values)/2)
	for _, value := range values {
		switch typed := value.(type) {
		case map[string]any:
			x, _ := numberValue(typed["x"])
			y, _ := numberValue(typed["y"])
			points = append(points, boardPoint{X: x, Y: y})
		case []any:
			if len(typed) >= 2 {
				x, _ := numberValue(typed[0])
				y, _ := numberValue(typed[1])
				points = append(points, boardPoint{X: x, Y: y})
			}
		case float64:
			// Flat numeric arrays are handled below.
		}
	}
	if len(points) == 0 {
		for index := 0; index+1 < len(values); index += 2 {
			x, xok := numberValue(values[index])
			y, yok := numberValue(values[index+1])
			if xok && yok {
				points = append(points, boardPoint{X: x, Y: y})
			}
		}
	}
	return points, nil
}

func parsePointString(value string) []boardPoint {
	fields := strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' || r == ';' || r == '\n' || r == '\t' })
	points := make([]boardPoint, 0, len(fields)/2)
	for index := 0; index+1 < len(fields); index += 2 {
		x, errX := strconv.ParseFloat(fields[index], 64)
		y, errY := strconv.ParseFloat(fields[index+1], 64)
		if errX == nil && errY == nil {
			points = append(points, boardPoint{X: x, Y: y})
		}
	}
	return points
}

func numberValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	case string:
		parsed, err := strconv.ParseFloat(typed, 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

func ellipseGeometry(item boardItem) (float64, float64, float64, float64) {
	cx, cy := item.CX, item.CY
	if cx == 0 && cy == 0 {
		cx, cy = item.X+item.Width/2, item.Y+item.Height/2
	}
	rx, ry := item.RX, item.RY
	if rx == 0 {
		rx = item.Width / 2
	}
	if ry == 0 {
		ry = item.Height / 2
	}
	return cx, cy, math.Max(rx, 1), math.Max(ry, 1)
}

func lineGeometry(item boardItem) (float64, float64, float64, float64) {
	if points, _ := parseBoardPoints([]boardItem{item}); len(points) >= 2 {
		return points[0].X, points[0].Y, points[len(points)-1].X, points[len(points)-1].Y
	}
	return item.X1, item.Y1, item.X2, item.Y2
}

func pointsAttribute(points []boardPoint) string {
	parts := make([]string, 0, len(points))
	for _, point := range points {
		parts = append(parts, num(point.X)+","+num(point.Y))
	}
	return strings.Join(parts, " ")
}

func freehandPath(points []boardPoint) string {
	if len(points) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "M %s %s", num(points[0].X), num(points[0].Y))
	for _, point := range points[1:] {
		fmt.Fprintf(&b, " L %s %s", num(point.X), num(point.Y))
	}
	return b.String()
}

func boardBounds(board boardDocument, points []boardPoint) (float64, float64, float64, float64) {
	minX, minY := 0.0, 0.0
	maxX, maxY := board.Width, board.Height
	include := func(x, y float64) {
		minX = math.Min(minX, x)
		minY = math.Min(minY, y)
		maxX = math.Max(maxX, x)
		maxY = math.Max(maxY, y)
	}
	for _, point := range points {
		include(point.X, point.Y)
	}
	for _, item := range board.Items {
		switch strings.ToLower(item.Type) {
		case "ellipse":
			cx, cy, rx, ry := ellipseGeometry(item)
			include(cx-rx, cy-ry)
			include(cx+rx, cy+ry)
		case "line", "arrow":
			include(item.X1, item.Y1)
			include(item.X2, item.Y2)
		default:
			include(item.X, item.Y)
			include(item.X+item.Width, item.Y+item.Height)
		}
	}
	if maxX <= minX {
		maxX = minX + 1
	}
	if maxY <= minY {
		maxY = minY + 1
	}
	return minX, minY, maxX, maxY
}

func num(value float64) string {
	if math.Abs(value) < 0.000001 {
		value = 0
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}
