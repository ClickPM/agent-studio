package dc

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Part kinds returned by ParseHoles.
const (
	PartText    = "text"
	PartHole    = "hole"
	PartInvalid = "invalid"
)

// Part is one exact source span. Text parts are literal text; hole parts contain
// either a resolved literal Value or a dotted Path. Invalid parts preserve the
// raw expression so an editor can highlight it without evaluating JavaScript.
type Part struct {
	Kind       string `json:"kind"`
	Raw        string `json:"raw"`
	Text       string `json:"text,omitempty"`
	Start      int    `json:"start"`
	End        int    `json:"end"`
	Path       string `json:"path,omitempty"`
	Expression string `json:"expression,omitempty"`
	Value      any    `json:"value,omitempty"`
	Literal    bool   `json:"literal,omitempty"`
	Undefined  bool   `json:"undefined,omitempty"`
	Error      string `json:"error,omitempty"`
}

var numberPattern = regexp.MustCompile(`^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?$`)

// ParseHoles parses {{ ... }} spans without evaluating anything. Supported
// expressions are strictly dotted identifier paths and JSON-style literals plus
// undefined. Function calls, indexing, operators, template strings, and every
// other JavaScript construct are returned as Kind "invalid".
func ParseHoles(text string) []Part {
	var parts []Part
	cursor := 0
	for cursor < len(text) {
		open := strings.Index(text[cursor:], "{{")
		if open < 0 {
			parts = appendText(parts, text[cursor:], cursor)
			break
		}
		open += cursor
		if open > cursor {
			parts = appendText(parts, text[cursor:open], cursor)
		}
		closeRelative := strings.Index(text[open+2:], "}}")
		if closeRelative < 0 {
			parts = append(parts, Part{Kind: PartInvalid, Raw: text[open:], Expression: text[open+2:], Start: open, End: len(text), Error: "unclosed interpolation"})
			return parts
		}
		close := open + 2 + closeRelative
		end := close + 2
		raw := text[open:end]
		expression := strings.TrimSpace(text[open+2 : close])
		part := Part{Kind: PartHole, Raw: raw, Expression: expression, Start: open, End: end}
		switch {
		case expression == "":
			part.Kind, part.Error = PartInvalid, "empty interpolation"
		case expression == "undefined":
			part.Literal, part.Undefined = true, true
		case expression == "null":
			part.Literal, part.Value = true, nil
		case expression == "true":
			part.Literal, part.Value = true, true
		case expression == "false":
			part.Literal, part.Value = true, false
		case numberPattern.MatchString(expression):
			part.Literal = true
			number, err := strconv.ParseFloat(expression, 64)
			if err != nil || math.IsInf(number, 0) || math.IsNaN(number) {
				part.Kind, part.Error = PartInvalid, "invalid number literal"
			} else {
				part.Value = number
			}
		case strings.HasPrefix(expression, `"`):
			part.Literal = true
			var value string
			if err := json.Unmarshal([]byte(expression), &value); err != nil || !strings.HasSuffix(expression, `"`) {
				part.Kind, part.Error = PartInvalid, "invalid string literal"
			} else {
				part.Value = value
			}
		case strings.HasPrefix(expression, "'"):
			part.Literal = true
			value, err := parseSingleQuoted(expression)
			if err != nil {
				part.Kind, part.Error = PartInvalid, err.Error()
			} else {
				part.Value = value
			}
		case holePathPattern.MatchString(expression):
			part.Path = expression
		default:
			part.Kind, part.Error = PartInvalid, "expression is not a dotted path or supported literal"
		}
		parts = append(parts, part)
		cursor = end
	}
	return parts
}

func appendText(parts []Part, value string, start int) []Part {
	if value == "" {
		return parts
	}
	return append(parts, Part{Kind: PartText, Raw: value, Text: value, Start: start, End: start + len(value)})
}

func parseSingleQuoted(value string) (string, error) {
	if len(value) < 2 || value[len(value)-1] != '\'' {
		return "", fmtError("unterminated string literal")
	}
	var out strings.Builder
	for i := 1; i < len(value)-1; i++ {
		if value[i] != '\\' {
			if value[i] == '\'' {
				return "", fmtError("unescaped quote in string literal")
			}
			out.WriteByte(value[i])
			continue
		}
		i++
		if i >= len(value)-1 {
			return "", fmtError("unterminated string escape")
		}
		switch value[i] {
		case 'n':
			out.WriteByte('\n')
		case 'r':
			out.WriteByte('\r')
		case 't':
			out.WriteByte('\t')
		case 'b':
			out.WriteByte('\b')
		case 'f':
			out.WriteByte('\f')
		case '\\', '\'', '"', '/':
			out.WriteByte(value[i])
		case 'u':
			if i+4 >= len(value)-1 {
				return "", fmtError("short unicode escape")
			}
			code, err := strconv.ParseUint(value[i+1:i+5], 16, 16)
			if err != nil {
				return "", fmtError("invalid unicode escape")
			}
			out.WriteRune(rune(code))
			i += 4
		default:
			return "", fmtError("unsupported string escape")
		}
	}
	return out.String(), nil
}

func fmtError(message string) error { return &holeError{message: message} }

type holeError struct{ message string }

func (e *holeError) Error() string { return e.message }
