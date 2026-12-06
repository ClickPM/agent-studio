package conformance

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

type rgb struct{ r, g, b float64 }

// parseColor implements the CSS color forms accepted in token files. Alpha is
// validated but deliberately ignored for WCAG contrast, which is defined on
// opaque foreground/background colors.
func parseColor(value string) (rgb, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return rgb{}, fmt.Errorf("empty color")
	}
	if strings.HasPrefix(value, "#") {
		return parseHex(value[1:])
	}
	switch value {
	case "black":
		return rgb{}, nil
	case "white":
		return rgb{255, 255, 255}, nil
	case "purple":
		return rgb{128, 0, 128}, nil
	case "rebeccapurple":
		return rgb{102, 51, 153}, nil
	case "red":
		return rgb{255, 0, 0}, nil
	case "green":
		return rgb{0, 128, 0}, nil
	case "blue":
		return rgb{0, 0, 255}, nil
	}
	if strings.HasPrefix(value, "rgb") {
		return parseFunctionalColor(value, false)
	}
	if strings.HasPrefix(value, "hsl") {
		return parseFunctionalColor(value, true)
	}
	return rgb{}, fmt.Errorf("unsupported color %q", value)
}

func parseHex(hex string) (rgb, error) {
	switch len(hex) {
	case 3, 4:
		var expanded strings.Builder
		for _, char := range hex[:3] {
			expanded.WriteRune(char)
			expanded.WriteRune(char)
		}
		hex = expanded.String()
	case 6, 8:
		if len(hex) == 8 {
			hex = hex[:6]
		}
	default:
		return rgb{}, fmt.Errorf("invalid hex color")
	}
	value, err := strconv.ParseUint(hex, 16, 24)
	if err != nil {
		return rgb{}, fmt.Errorf("invalid hex color")
	}
	return rgb{float64((value >> 16) & 255), float64((value >> 8) & 255), float64(value & 255)}, nil
}

func parseFunctionalColor(value string, hsl bool) (rgb, error) {
	open := strings.IndexByte(value, '(')
	if open < 0 || !strings.HasSuffix(value, ")") {
		return rgb{}, fmt.Errorf("invalid color function")
	}
	prefix := value[:open]
	if prefix != "rgb" && prefix != "rgba" && prefix != "hsl" && prefix != "hsla" {
		return rgb{}, fmt.Errorf("invalid color function %q", prefix)
	}
	body := strings.TrimSpace(value[open+1 : len(value)-1])
	body = strings.ReplaceAll(body, ",", " ")
	body = strings.ReplaceAll(body, "/", " ")
	fields := strings.Fields(body)
	if len(fields) < 3 || len(fields) > 4 {
		return rgb{}, fmt.Errorf("invalid color components")
	}
	component := func(input string, numericScale, percentScale float64) (float64, error) {
		if strings.HasSuffix(input, "%") {
			input = strings.TrimSuffix(input, "%")
			percentage, err := strconv.ParseFloat(input, 64)
			if err != nil {
				return 0, err
			}
			return percentage * percentScale / 100, nil
		}
		number, err := strconv.ParseFloat(input, 64)
		return number * numericScale, err
	}
	if hsl {
		hue, err := strconv.ParseFloat(strings.TrimSuffix(fields[0], "deg"), 64)
		if err != nil {
			return rgb{}, err
		}
		saturation, err := component(fields[1], 1, 1)
		if err != nil {
			return rgb{}, err
		}
		lightness, err := component(fields[2], 1, 1)
		if err != nil {
			return rgb{}, err
		}
		saturation = math.Max(0, math.Min(1, saturation))
		lightness = math.Max(0, math.Min(1, lightness))
		chroma := (1 - math.Abs(2*lightness-1)) * saturation
		section := hue / 60
		secondary := chroma * (1 - math.Abs(math.Mod(section, 2)-1))
		var r, g, b float64
		switch {
		case section < 1:
			r, g, b = chroma, secondary, 0
		case section < 2:
			r, g, b = secondary, chroma, 0
		case section < 3:
			r, g, b = 0, chroma, secondary
		case section < 4:
			r, g, b = 0, secondary, chroma
		case section < 5:
			r, g, b = secondary, 0, chroma
		default:
			r, g, b = chroma, 0, secondary
		}
		match := lightness - chroma/2
		return rgb{(r + match) * 255, (g + match) * 255, (b + match) * 255}, nil
	}
	r, err := component(fields[0], 1, 255)
	if err != nil {
		return rgb{}, err
	}
	g, err := component(fields[1], 1, 255)
	if err != nil {
		return rgb{}, err
	}
	b, err := component(fields[2], 1, 255)
	if err != nil {
		return rgb{}, err
	}
	for _, channel := range []float64{r, g, b} {
		if channel < 0 || channel > 255 || math.IsNaN(channel) {
			return rgb{}, fmt.Errorf("RGB channel out of range")
		}
	}
	return rgb{r, g, b}, nil
}

func linearChannel(channel float64) float64 {
	value := channel / 255
	if value <= 0.04045 {
		return value / 12.92
	}
	return math.Pow((value+0.055)/1.055, 2.4)
}

func luminance(color rgb) float64 {
	return 0.2126*linearChannel(color.r) + 0.7152*linearChannel(color.g) + 0.0722*linearChannel(color.b)
}

// contrastRatio returns the exact WCAG 2.1 relative-luminance ratio.
func contrastRatio(foreground, background rgb) float64 {
	left, right := luminance(foreground), luminance(background)
	if left < right {
		left, right = right, left
	}
	return (left + 0.05) / (right + 0.05)
}

func isPurple(color rgb) bool {
	r, g, b := color.r/255, color.g/255, color.b/255
	max := math.Max(r, math.Max(g, b))
	min := math.Min(r, math.Min(g, b))
	delta := max - min
	if delta == 0 {
		return false
	}
	lightness := (max + min) / 2
	saturation := delta / (1 - math.Abs(2*lightness-1))
	var hue float64
	switch max {
	case r:
		hue = 60 * math.Mod((g-b)/delta, 6)
	case g:
		hue = 60 * ((b-r)/delta + 2)
	default:
		hue = 60 * ((r-g)/delta + 4)
	}
	if hue < 0 {
		hue += 360
	}
	return hue >= 260 && hue <= 320 && saturation >= 0.15
}
