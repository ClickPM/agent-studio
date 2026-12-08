package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
)

// ColorSample is a measured CSS color and its occurrence count.
type ColorSample struct {
	Color string `json:"color"`
	Count int    `json:"count"`
	Role  string `json:"role,omitempty"`
}

// TypeSample is one measured typography combination.
type TypeSample struct {
	Family     string  `json:"family"`
	Size       float64 `json:"size"`
	Weight     int     `json:"weight"`
	LineHeight float64 `json:"lineHeight"`
	Count      int     `json:"count"`
}

// TransitionSample is one computed transition duration/property pair.
type TransitionSample struct {
	Property string  `json:"property"`
	Duration float64 `json:"durationMs"`
}

// TasteProfile contains deterministic DOM/CSS measurements from a rendered page.
type TasteProfile struct {
	URL          string             `json:"url"`
	Palette      []ColorSample      `json:"palette"`
	FontFamilies []string           `json:"fontFamilies"`
	TypeScale    []TypeSample       `json:"typeScale"`
	Radii        []string           `json:"radii"`
	Shadows      []string           `json:"shadows"`
	Spacing      []float64          `json:"spacing"`
	Transitions  []TransitionSample `json:"transitions"`
}

// TasteExtract navigates to targetURL and measures visible computed styles. It
// does not execute page-provided measurement code beyond inert style reads.
func (c *Controller) TasteExtract(ctx context.Context, targetURL string) (TasteProfile, error) {
	var profile TasteProfile
	if err := validateTargetURL(targetURL); err != nil {
		return profile, err
	}
	ctx, cancel := operationContext(ctx, 30*time.Second)
	defer cancel()
	page, err := c.openPage(ctx, targetURL, 1440, 900, 0)
	if err != nil {
		return profile, err
	}
	defer closePage(page)
	object, err := page.Context(ctx).Eval(tasteScript)
	if err != nil {
		return profile, fmt.Errorf("browser: extract taste: %w", err)
	}
	data, err := object.Value.MarshalJSON()
	if err != nil {
		return profile, fmt.Errorf("browser: decode taste: %w", err)
	}
	if err := json.Unmarshal(data, &profile); err != nil {
		return profile, fmt.Errorf("browser: decode taste profile: %w", err)
	}
	profile.URL = targetURL
	return profile, nil
}

// TasteToTokens converts a measured profile directly to Artifact Studio's
// tokens.json object shape. No source page CSS is copied verbatim; values are
// normalized into named semantic tokens.
func TasteToTokens(profile TasteProfile) map[string]any {
	colors := map[string]any{
		"background": "#ffffff", "foreground": "#171717", "primary": "#155eef",
		"muted": "#525252", "border": "#d4d4d8", "surface": "#ffffff",
	}
	var background, foreground string
	for _, sample := range profile.Palette {
		if sample.Role == "background" {
			background = normalizeMeasuredColor(sample.Color)
			break
		}
	}
	if background == "" && len(profile.Palette) > 0 {
		background = normalizeMeasuredColor(profile.Palette[0].Color)
	}
	if background != "" {
		colors["background"] = background
	}
	backgroundRGB, backgroundOK := parseSimpleColor(background)
	bestContrast := -1.0
	for _, sample := range profile.Palette {
		candidate := normalizeMeasuredColor(sample.Color)
		rgb, ok := parseSimpleColor(candidate)
		if !ok || candidate == background {
			continue
		}
		contrast := 1.0
		if backgroundOK {
			contrast = simpleContrast(rgb, backgroundRGB)
		}
		if contrast > bestContrast {
			bestContrast, foreground = contrast, candidate
		}
	}
	if foreground == "" {
		foreground = "#171717"
	}
	colors["foreground"] = foreground
	primary := ""
	bestSaturation := -1.0
	for _, sample := range profile.Palette {
		candidate := normalizeMeasuredColor(sample.Color)
		rgb, ok := parseSimpleColor(candidate)
		if !ok || candidate == background || candidate == foreground {
			continue
		}
		saturation := simpleSaturation(rgb)
		if saturation > bestSaturation && simpleContrast(rgb, backgroundRGB) >= 1.8 {
			bestSaturation, primary = saturation, candidate
		}
	}
	if primary == "" {
		primary = "#155eef"
	}
	colors["primary"] = primary
	colors["muted"] = foreground
	colors["border"] = primary
	colors["surface"] = background

	family := "Inter, system-ui, sans-serif"
	if len(profile.FontFamilies) > 0 && strings.TrimSpace(profile.FontFamilies[0]) != "" {
		family = profile.FontFamilies[0]
	}
	fontSize, fontWeight, lineHeight := 16.0, 400, 1.5
	if len(profile.TypeScale) > 0 {
		mostUsed := profile.TypeScale[0]
		for _, sample := range profile.TypeScale[1:] {
			if sample.Count > mostUsed.Count {
				mostUsed = sample
			}
		}
		if mostUsed.Size > 0 {
			fontSize = mostUsed.Size
		}
		if mostUsed.Weight > 0 {
			fontWeight = mostUsed.Weight
		}
		if mostUsed.LineHeight > 0 {
			lineHeight = mostUsed.LineHeight
		}
	}
	spacing := map[string]any{"xs": "4px", "sm": "8px", "md": "16px", "lg": "24px", "xl": "32px"}
	uniqueSpacing := uniquePositiveFloats(profile.Spacing)
	if len(uniqueSpacing) > 0 {
		names := []string{"xs", "sm", "md", "lg", "xl"}
		for index, value := range uniqueSpacing {
			if index >= len(names) {
				break
			}
			spacing[names[index]] = fmt.Sprintf("%gpx", value)
		}
	}
	radii := map[string]any{"sm": "4px", "md": "8px", "lg": "16px"}
	if len(profile.Radii) > 0 {
		radii["sm"] = profile.Radii[0]
	}
	if len(profile.Radii) > 1 {
		radii["md"] = profile.Radii[1]
	}
	if len(profile.Radii) > 2 {
		radii["lg"] = profile.Radii[2]
	}
	shadows := map[string]any{"none": "none"}
	if len(profile.Shadows) > 0 {
		shadows["sm"] = profile.Shadows[0]
	}
	transitions := map[string]any{"fast": "100ms", "base": "160ms", "slow": "200ms"}
	for _, transition := range profile.Transitions {
		if transition.Duration <= 0 {
			continue
		}
		name := "base"
		if transition.Duration <= 100 {
			name = "fast"
		} else if transition.Duration > 160 {
			name = "slow"
		}
		transitions[name] = fmt.Sprintf("%gms", transition.Duration)
	}
	theme := map[string]any{
		"colors":     colors,
		"typography": map[string]any{"fontFamily": family, "fontSize": fmt.Sprintf("%gpx", fontSize), "fontWeight": fontWeight, "lineHeight": lineHeight},
		"spacing":    spacing, "radii": radii, "shadows": shadows, "transitions": transitions,
	}
	return map[string]any{
		"name": "Extracted Design System", "version": 1, "themes": map[string]any{"light": theme},
		"contrastPairs": []any{map[string]any{"name": "body", "theme": "light", "foreground": "colors.foreground", "background": "colors.background", "size": "normal"}},
		"metadata":      map[string]any{"sourceURL": profile.URL, "generatedBy": "artifact-studio taste"},
	}
}

func uniquePositiveFloats(values []float64) []float64 {
	seen := map[float64]bool{}
	var out []float64
	for _, value := range values {
		if value <= 0 || math.IsNaN(value) || math.IsInf(value, 0) || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Float64s(out)
	return out
}

func normalizeMeasuredColor(value string) string {
	if rgb, ok := parseSimpleColor(value); ok {
		channel := func(number float64) string { return fmt.Sprintf("%02x", max(0, min(255, int(math.Round(number))))) }
		return "#" + channel(rgb[0]) + channel(rgb[1]) + channel(rgb[2])
	}
	return strings.ToLower(strings.TrimSpace(value))
}

func parseSimpleColor(value string) ([3]float64, bool) {
	var out [3]float64
	value = strings.ToLower(strings.TrimSpace(value))
	if strings.HasPrefix(value, "#") {
		hex := strings.TrimPrefix(value, "#")
		if len(hex) == 3 {
			expanded := []byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]}
			hex = string(expanded)
		}
		if len(hex) != 6 {
			return out, false
		}
		number, err := strconv.ParseUint(hex, 16, 24)
		if err != nil {
			return out, false
		}
		return [3]float64{float64(number >> 16), float64((number >> 8) & 255), float64(number & 255)}, true
	}
	open := strings.IndexByte(value, '(')
	if open < 0 || !strings.HasSuffix(value, ")") {
		return out, false
	}
	fields := strings.FieldsFunc(value[open+1:len(value)-1], func(char rune) bool { return char == ',' || char == '/' || char == ' ' })
	if len(fields) < 3 {
		return out, false
	}
	for index := 0; index < 3; index++ {
		number, err := strconv.ParseFloat(fields[index], 64)
		if err != nil {
			return out, false
		}
		out[index] = number
	}
	return out, true
}

func linear(value float64) float64 {
	channel := value / 255
	if channel <= 0.04045 {
		return channel / 12.92
	}
	return math.Pow((channel+0.055)/1.055, 2.4)
}

func simpleLuminance(color [3]float64) float64 {
	return 0.2126*linear(color[0]) + 0.7152*linear(color[1]) + 0.0722*linear(color[2])
}

func simpleContrast(left, right [3]float64) float64 {
	a, b := simpleLuminance(left), simpleLuminance(right)
	if a < b {
		a, b = b, a
	}
	return (a + 0.05) / (b + 0.05)
}

func simpleSaturation(color [3]float64) float64 {
	max := math.Max(color[0], math.Max(color[1], color[2]))
	min := math.Min(color[0], math.Min(color[1], color[2]))
	if max == 0 {
		return 0
	}
	return (max - min) / max
}

func validateTargetURL(targetURL string) error {
	parsed, err := url.Parse(targetURL)
	if err != nil {
		return fmt.Errorf("browser: invalid target URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" && parsed.Scheme != "file" {
		return fmt.Errorf("browser: unsupported target URL scheme %q", parsed.Scheme)
	}
	if parsed.Scheme != "file" && parsed.Host == "" {
		return fmt.Errorf("browser: target URL has no host")
	}
	return nil
}

func (c *Controller) openPage(ctx context.Context, targetURL string, width, height int, timeout time.Duration) (*rod.Page, error) {
	if c == nil || c.browser == nil {
		return nil, fmt.Errorf("%w: controller is not initialized", ErrBrowserUnavailable)
	}
	page, err := c.browser.Context(ctx).Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		return nil, fmt.Errorf("browser: create page: %w", err)
	}
	if err := page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{Width: width, Height: height, DeviceScaleFactor: 1, Mobile: false}); err != nil {
		_ = page.Close()
		return nil, fmt.Errorf("browser: set viewport: %w", err)
	}
	navigation := page.Context(ctx)
	if timeout > 0 {
		navigation = navigation.Timeout(timeout)
	}
	if err := navigation.Navigate(targetURL); err != nil {
		_ = page.Close()
		return nil, fmt.Errorf("browser: navigate: %w", err)
	}
	if err := page.Context(ctx).WaitLoad(); err != nil {
		_ = page.Close()
		return nil, fmt.Errorf("browser: wait for load: %w", err)
	}
	return page, nil
}

func closePage(page *rod.Page) {
	if page == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = page.Context(ctx).Close()
}

const tasteScript = `(() => {
  const transparent = (value) => !value || value === 'transparent' || value === 'rgba(0, 0, 0, 0)';
  const palette = new Map();
  const fonts = new Map();
  const types = new Map();
  const radii = new Set();
  const shadows = new Set();
  const spacing = new Set();
  const transitions = [];
  const addColor = (value, role) => {
    value = (value || '').trim();
    if (transparent(value)) return;
    const key = value + '|' + (role || '');
    palette.set(key, {color: value, count: (palette.get(key)?.count || 0) + 1, role: role || ''});
  };
  const addPixels = (value) => {
    for (const match of String(value || '').matchAll(/(-?\d*\.?\d+)px/g)) {
      const number = Number(match[1]);
      if (number > 0 && number <= 256) spacing.add(Math.round(number * 100) / 100);
    }
  };
  const all = Array.from(document.querySelectorAll('*')).slice(0, 1200);
  for (const element of all) {
    const style = getComputedStyle(element);
    const rect = element.getBoundingClientRect();
    if (style.display === 'none' || style.visibility === 'hidden' || Number(style.opacity) === 0 || rect.width === 0 || rect.height === 0) continue;
    const role = element === document.body || element === document.documentElement ? 'background' : '';
    addColor(style.backgroundColor, role);
    addColor(style.color, role === 'background' ? 'foreground' : '');
    addColor(style.borderTopColor);
    const family = style.fontFamily.trim();
    if (family) {
      fonts.set(family, (fonts.get(family) || 0) + 1);
      const size = Math.round(parseFloat(style.fontSize) * 100) / 100;
      const weight = Number(style.fontWeight) || 400;
      const lineHeight = parseFloat(style.lineHeight) / (parseFloat(style.fontSize) || 1);
      const key = family + '|' + size + '|' + weight + '|' + lineHeight;
      const previous = types.get(key);
      types.set(key, previous ? {...previous, count: previous.count + 1} : {family, size, weight, lineHeight, count: 1});
    }
    for (const value of [style.borderTopLeftRadius, style.borderTopRightRadius, style.borderBottomLeftRadius, style.borderBottomRightRadius]) {
      if (value && value !== '0px') radii.add(value);
    }
    if (style.boxShadow && style.boxShadow !== 'none') shadows.add(style.boxShadow);
    for (const value of [style.marginTop, style.marginRight, style.marginBottom, style.marginLeft, style.paddingTop, style.paddingRight, style.paddingBottom, style.paddingLeft, style.gap, style.rowGap, style.columnGap]) addPixels(value);
    const durations = style.transitionDuration.split(',').map((value) => parseFloat(value) * (value.trim().endsWith('ms') ? 1 : 1000));
    const properties = style.transitionProperty.split(',').map((value) => value.trim());
    durations.forEach((duration, index) => {
      if (duration > 0 && transitions.length < 100) transitions.push({property: properties[index % properties.length] || 'all', durationMs: Math.round(duration * 100) / 100});
    });
  }
  for (const element of Array.from(document.querySelectorAll('style')).slice(0, 30)) {
    for (const match of element.textContent.matchAll(/--[\w-]+\s*:\s*([^;]+)/g)) {
      const value = match[1].trim();
      if (/^#[\da-f]{3,8}$/i.test(value) || /^rgba?\(/i.test(value) || /^hsla?\(/i.test(value)) addColor(value, 'variable');
    }
  }
  const sortedPalette = Array.from(palette.values()).sort((a, b) => b.count - a.count || a.color.localeCompare(b.color)).slice(0, 16);
  const sortedFonts = Array.from(fonts.entries()).sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).slice(0, 8).map((entry) => entry[0]);
  const sortedTypes = Array.from(types.values()).sort((a, b) => b.count - a.count || a.size - b.size).slice(0, 20);
  const sortedRadii = Array.from(radii).sort((a, b) => (parseFloat(a) || 0) - (parseFloat(b) || 0)).slice(0, 12);
  const sortedShadows = Array.from(shadows).sort().slice(0, 12);
  return {palette: sortedPalette, fontFamilies: sortedFonts, typeScale: sortedTypes, radii: sortedRadii, shadows: sortedShadows, spacing: Array.from(spacing).sort((a,b) => a-b), transitions};
})()`
