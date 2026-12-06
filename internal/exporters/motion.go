package exporters

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

func (m *Manager) exportMotion(ctx context.Context, req ExportRequest, outputPath string) error {
	switch req.Format {
	case "mp4", "gif":
		renderer, err := m.browser()
		if err != nil {
			return err
		}
		target := req.targetURL()
		if strings.TrimSpace(target) == "" {
			return fmt.Errorf("export: motion %s export requires a target URL", req.Format)
		}
		fps := req.FPS
		if fps <= 0 {
			fps = 30
		}
		duration := req.DurationSec
		if duration <= 0 {
			duration = 5
		}
		width, height := req.Width, req.Height
		if width <= 0 {
			width = 1280
		}
		if height <= 0 {
			height = 720
		}
		frameDir, err := os.MkdirTemp(filepath.Dir(outputPath), ".frames-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(frameDir)
		frames, err := renderer.CaptureFrames(ctx, target, width, height, fps, duration, frameDir)
		if err != nil {
			return fmt.Errorf("export: capture motion frames: %w", err)
		}
		if len(frames) == 0 {
			return fmt.Errorf("export: browser renderer captured no frames")
		}
		if req.Format == "mp4" {
			err = EncodeFramesToMP4(ctx, frameDir, outputPath, fps)
		} else {
			err = EncodeFramesToGIF(ctx, frameDir, outputPath, fps)
		}
		if err != nil {
			return fmt.Errorf("export: encode %s: %w", req.Format, err)
		}
		return nil
	case "html":
		return exportMotionHTML(req.RootDir, req.DurationSec, outputPath)
	case "zip":
		return zipDirectory(ctx, req.RootDir, outputPath)
	default:
		return fmt.Errorf("export: motion does not support format %q", req.Format)
	}
}

// EncodeFramesToMP4 encodes an image sequence in frameDir into a real H.264 MP4.
// If fps is omitted, 30 fps is used.
func EncodeFramesToMP4(ctx context.Context, frameDir, outputPath string, fps ...int) error {
	frameRate := 30
	if len(fps) > 0 && fps[0] > 0 {
		frameRate = fps[0]
	}
	frames, err := motionFrames(frameDir)
	if err != nil {
		return err
	}
	listPath, cleanup, err := frameConcatList(frames, frameRate)
	if err != nil {
		return err
	}
	defer cleanup()
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return err
	}
	filter := fmt.Sprintf("fps=%d,scale=trunc(iw/2)*2:trunc(ih/2)*2", frameRate)
	args := []string{
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "concat", "-safe", "0", "-i", listPath,
		"-vf", filter,
		"-c:v", "libx264", "-preset", "medium", "-crf", "20",
		"-pix_fmt", "yuv420p", "-movflags", "+faststart",
		outputPath,
	}
	return runFFmpeg(ctx, args...)
}

// EncodeFramesToGIF encodes an image sequence using FFmpeg's palettegen and
// paletteuse filters for substantially crisper colors than a direct GIF encode.
func EncodeFramesToGIF(ctx context.Context, frameDir, outputPath string, fps ...int) error {
	frameRate := 30
	if len(fps) > 0 && fps[0] > 0 {
		frameRate = fps[0]
	}
	frames, err := motionFrames(frameDir)
	if err != nil {
		return err
	}
	listPath, cleanup, err := frameConcatList(frames, frameRate)
	if err != nil {
		return err
	}
	defer cleanup()
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return err
	}
	palette, err := os.CreateTemp(filepath.Dir(outputPath), ".palette-*.png")
	if err != nil {
		return err
	}
	palettePath := palette.Name()
	palette.Close()
	defer os.Remove(palettePath)

	paletteArgs := []string{
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "concat", "-safe", "0", "-i", listPath,
		"-vf", fmt.Sprintf("fps=%d,palettegen=max_colors=256:stats_mode=diff", frameRate),
		"-frames:v", "1", palettePath,
	}
	if err := runFFmpeg(ctx, paletteArgs...); err != nil {
		return fmt.Errorf("generate GIF palette: %w", err)
	}
	filter := fmt.Sprintf("[0:v]fps=%d[frames];[frames][1:v]paletteuse=dither=sierra2_4a", frameRate)
	encodeArgs := []string{
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "concat", "-safe", "0", "-i", listPath,
		"-i", palettePath,
		"-filter_complex", filter,
		"-loop", "0", outputPath,
	}
	return runFFmpeg(ctx, encodeArgs...)
}

func motionFrames(frameDir string) ([]string, error) {
	entries, err := os.ReadDir(frameDir)
	if err != nil {
		return nil, fmt.Errorf("read frame directory: %w", err)
	}
	frames := []string{}
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || strings.HasPrefix(strings.ToLower(entry.Name()), "palette") {
			continue
		}
		switch strings.ToLower(filepath.Ext(entry.Name())) {
		case ".png", ".jpg", ".jpeg", ".webp", ".bmp":
			frames = append(frames, filepath.Join(frameDir, entry.Name()))
		}
	}
	sort.Strings(frames)
	if len(frames) == 0 {
		return nil, fmt.Errorf("no image frames found in %s", frameDir)
	}
	return frames, nil
}

func frameConcatList(frames []string, fps int) (string, func(), error) {
	file, err := os.CreateTemp("", "studio-frames-*.txt")
	if err != nil {
		return "", func() {}, err
	}
	path := file.Name()
	cleanup := func() { os.Remove(path) }
	duration := 1.0 / float64(fps)
	var b strings.Builder
	for _, frame := range frames {
		abs, err := filepath.Abs(frame)
		if err != nil {
			file.Close()
			cleanup()
			return "", func() {}, err
		}
		fmt.Fprintf(&b, "file '%s'\nduration %.9f\n", concatQuote(abs), duration)
	}
	// The concat demuxer requires the final file to be repeated for its duration
	// to be honored.
	abs, _ := filepath.Abs(frames[len(frames)-1])
	fmt.Fprintf(&b, "file '%s'\n", concatQuote(abs))
	if _, err := file.WriteString(b.String()); err != nil {
		file.Close()
		cleanup()
		return "", func() {}, err
	}
	if err := file.Close(); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return path, cleanup, nil
}

func concatQuote(path string) string {
	return strings.ReplaceAll(path, "'", "'\\''")
}

func runFFmpeg(ctx context.Context, args ...string) error {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return fmt.Errorf("ffmpeg is not installed or not on PATH: %w", err)
	}
	command := exec.CommandContext(ctx, ffmpeg, args...)
	output, err := command.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func exportMotionHTML(root string, requestedDuration float64, outputPath string) error {
	projectDir := filepath.Join(root, "project")
	files, _ := sortedFiles(filepath.Join(projectDir, "scenes"), "*.html")
	dcFiles, _ := sortedFiles(filepath.Join(projectDir, "scenes"), "*.dc.html")
	files = append(files, dcFiles...)
	sort.Strings(files)
	standalone := firstNonEmpty(
		firstExisting(filepath.Join(projectDir, "animation.html"), filepath.Join(projectDir, "index.html")),
	)
	if len(files) == 0 && standalone == "" {
		return fmt.Errorf("export: motion project contains no scenes")
	}

	scenes := []motionScene{}
	if len(files) > 0 {
		for index, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			styles, fragment, err := extractFragmentHTML(root, filepath.Dir(file), data)
			if err != nil {
				return err
			}
			scenes = append(scenes, motionScene{Name: strings.TrimSuffix(filepath.Base(file), filepath.Ext(file)), Styles: styles, Content: removeHTMLTag(fragment, "iframe"), Index: index})
		}
	} else {
		data, err := os.ReadFile(standalone)
		if err != nil {
			return err
		}
		styles, fragment, err := extractFragmentHTML(root, filepath.Dir(standalone), data)
		if err != nil {
			return err
		}
		scenes = append(scenes, motionScene{Name: "Animation", Styles: styles, Content: removeHTMLTag(fragment, "iframe")})
	}

	duration := requestedDuration
	if duration <= 0 {
		duration = 5
		var meta struct {
			Duration float64 `json:"duration"`
		}
		if readJSON(filepath.Join(root, "db", "film", "meta.json"), &meta) == nil && meta.Duration > 0 {
			duration = meta.Duration
		}
	}
	sceneDuration := duration / float64(len(scenes))
	for index := range scenes {
		scenes[index].Start = float64(index) * sceneDuration
		scenes[index].End = float64(index+1) * sceneDuration
	}

	var b strings.Builder
	b.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><title>Animation</title><style>" + motionPlayerCSS + "</style>")
	if tokens := designTokensCSS(root, projectDir); tokens != "" {
		b.WriteString("<style>" + strings.ReplaceAll(tokens, "</style", "<\\/style") + "</style>")
	}
	b.WriteString("</head><body><main id=\"stage\">")
	for _, scene := range scenes {
		fmt.Fprintf(&b, "<section class=\"scene\" data-start=\"%s\" data-end=\"%s\" style=\"display:none\">", num(scene.Start), num(scene.End))
		if scene.Styles != "" {
			b.WriteString("<style>" + strings.ReplaceAll(scene.Styles, "</style", "<\\/style") + "</style>")
		}
		b.WriteString(scene.Content)
		b.WriteString("</section>")
	}
	b.WriteString(`</main><div class="controls"><button id="toggle" type="button">Pause</button><button id="replay" type="button">Replay</button><input id="scrub" type="range" min="0" max="` + num(duration) + `" step="0.01" value="0" aria-label="Timeline"><span id="time">0.00s</span></div>`)
	payload := scriptJSON(scenes)
	b.WriteString(`<script>const scenes=` + string(payload) + `;const total=` + num(duration) + `;const stage=document.getElementById('stage');const nodes=[...stage.children];const toggle=document.getElementById('toggle');const replay=document.getElementById('replay');const scrub=document.getElementById('scrub');const time=document.getElementById('time');let playing=true,offset=0,started=performance.now();function draw(t){let shown=-1;for(let i=0;i<nodes.length;i++){const s=scenes[i];if(t>=s.Start&&t<s.End){shown=i;break}nodes[i].style.display='none'}if(shown<0&&nodes.length)shown=nodes.length-1;if(shown>=0)nodes[shown].style.display='block';window.__STUDIO_TIME__=t;scrub.value=t;time.textContent=t.toFixed(2)+'s'}function loop(now){if(playing){const t=((now-started)/1000+offset)%total;draw(t)}requestAnimationFrame(loop)}toggle.onclick=()=>{if(playing){offset=((performance.now()-started)/1000+offset)%total;playing=false;toggle.textContent='Play'}else{started=performance.now();playing=true;toggle.textContent='Pause'}};replay.onclick=()=>{offset=0;started=performance.now();playing=true;toggle.textContent='Pause';draw(0)};scrub.oninput=()=>{offset=parseFloat(scrub.value);started=performance.now();draw(offset)};draw(0);requestAnimationFrame(loop);</script></body></html>`)
	return writeAtomic(outputPath, []byte(b.String()), 0o644)
}

type motionScene struct {
	Name    string  `json:"name"`
	Styles  string  `json:"-"`
	Content string  `json:"-"`
	Index   int     `json:"index"`
	Start   float64 `json:"start"`
	End     float64 `json:"end"`
}

const motionPlayerCSS = `
:root{color-scheme:dark}*{box-sizing:border-box}html,body{margin:0;width:100%;height:100%;overflow:hidden;background:#090d18;color:#e2e8f0;font-family:Inter,ui-sans-serif,system-ui,sans-serif}#stage{position:absolute;inset:0}.scene{position:absolute;inset:0;overflow:hidden;background:#fff}.controls{position:fixed;left:50%;bottom:18px;transform:translateX(-50%);display:flex;align-items:center;gap:10px;padding:10px 14px;border-radius:999px;background:rgba(15,23,42,.86);backdrop-filter:blur(10px);box-shadow:0 8px 30px rgba(0,0,0,.28);font-size:12px}.controls button{border:1px solid #475569;background:#1e293b;color:#e2e8f0;border-radius:999px;padding:6px 12px;font:inherit;cursor:pointer}.controls button:hover{background:#334155}.controls input{width:min(38vw,360px);accent-color:#60a5fa}.controls span{min-width:48px;font-variant-numeric:tabular-nums;color:#cbd5e1}
`
