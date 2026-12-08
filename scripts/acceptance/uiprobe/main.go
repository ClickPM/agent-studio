// Command uiprobe drives a real headless Chromium through a JSON list of steps
// for the platform-v2 acceptance scripts. It is test tooling owned by the
// lead: it never imports Artifact Studio packages and only observes the product
// through the browser.
//
// Usage: go run ./scripts/acceptance/uiprobe --browser <path> --profile <dir> --steps <file.json>
//
// Each step is an object with exactly one operation key:
//
//	{"nav": "<url>"}                         navigate and wait for load
//	{"waitSelector": "<css>"}                wait until an element exists
//	{"waitText": "<substring>"}              wait until document.body.innerText contains it
//	{"waitURL": "<substring>"}               wait until location.href contains it
//	{"waitEval": "<js expression>"}          wait until the expression is truthy
//	{"click": "<css>"}                       click the first matching element
//	{"clickText": "<css>", "text": "<re>"}   click the first element matching css whose text matches re
//	{"input": "<css>", "value": "<text>"}    replace the element's text by typing ("" clears it)
//	{"select": "<css>", "value": "<v>"}      choose the <option value=v> of a native <select>
//	{"expectAttr": "<css>", "attr": "<name>", "contains": "<s>"}
//	{"expectNoText": "<substring>"}          fail if body text contains it
//	{"eval": "<js expression>"}              print the JSON value
//	{"sleepMs": 500}
//	{"touch": "<path>"}                      create a marker file (sync with the caller)
//	{"waitFile": "<path>"}                   wait until the caller creates a file
//
// Optional per-step "timeoutMs" (default 15000) and "label" (echoed in the
// JSON output line so callers can pick a value with jq).
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
)

type step map[string]any

func (s step) str(key string) string {
	value, _ := s[key].(string)
	return value
}

func (s step) timeout() time.Duration {
	if value, ok := s["timeoutMs"].(float64); ok && value > 0 {
		return time.Duration(value) * time.Millisecond
	}
	return 15 * time.Second
}

func main() {
	browserPath := flag.String("browser", os.Getenv("CHROME_PATH"), "Chromium-family executable")
	profile := flag.String("profile", "", "user data directory (reuse to keep cookies)")
	stepsPath := flag.String("steps", "", "JSON file with the step list")
	flag.Parse()
	if *browserPath == "" || *profile == "" || *stepsPath == "" {
		fmt.Fprintln(os.Stderr, "uiprobe: --browser, --profile and --steps are required")
		os.Exit(2)
	}
	data, err := os.ReadFile(*stepsPath)
	if err != nil {
		fail(nil, -1, err)
	}
	var steps []step
	if err := json.Unmarshal(data, &steps); err != nil {
		fail(nil, -1, fmt.Errorf("parse steps: %w", err))
	}
	controlURL, err := launcher.New().Bin(*browserPath).HeadlessNew(true).UserDataDir(*profile).
		Set("no-first-run").Set("no-default-browser-check").Set("disable-gpu").Launch()
	if err != nil {
		fail(nil, -1, fmt.Errorf("launch browser: %w", err))
	}
	browser := rod.New().ControlURL(controlURL)
	if err := browser.Connect(); err != nil {
		fail(nil, -1, fmt.Errorf("connect browser: %w", err))
	}
	defer browser.Close()
	page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		fail(nil, -1, fmt.Errorf("open page: %w", err))
	}
	for index, current := range steps {
		value, err := run(page, current)
		if err != nil {
			fail(page, index, err)
		}
		line, _ := json.Marshal(map[string]any{"step": index, "label": current.str("label"), "ok": true, "value": value})
		fmt.Println(string(line))
	}
}

func run(page *rod.Page, s step) (any, error) {
	limit := s.timeout()
	deadline := time.Now().Add(limit)
	p := page.Timeout(limit)
	switch {
	case s.str("nav") != "":
		if err := p.Navigate(s.str("nav")); err != nil {
			return nil, err
		}
		return s.str("nav"), p.WaitLoad()
	case s.str("waitSelector") != "":
		_, err := p.Element(s.str("waitSelector"))
		return s.str("waitSelector"), err
	case s.str("waitText") != "":
		want := s.str("waitText")
		return want, poll(deadline, func() (bool, error) {
			text, err := bodyText(page)
			return strings.Contains(text, want), err
		})
	case s.str("waitURL") != "":
		want := s.str("waitURL")
		return want, poll(deadline, func() (bool, error) {
			info, err := page.Info()
			if err != nil {
				return false, err
			}
			return strings.Contains(info.URL, want), nil
		})
	case s.str("waitEval") != "":
		expression := s.str("waitEval")
		return expression, poll(deadline, func() (bool, error) {
			result, err := page.Eval("() => Boolean(" + expression + ")")
			if err != nil {
				return false, nil
			}
			return result.Value.Bool(), nil
		})
	case s.str("click") != "":
		element, err := p.Element(s.str("click"))
		if err != nil {
			return nil, err
		}
		return s.str("click"), element.Click(proto.InputMouseButtonLeft, 1)
	case s.str("clickText") != "":
		if _, err := regexp.Compile(s.str("text")); err != nil {
			return nil, err
		}
		element, err := p.ElementR(s.str("clickText"), s.str("text"))
		if err != nil {
			return nil, err
		}
		return s.str("text"), element.Click(proto.InputMouseButtonLeft, 1)
	case s.str("input") != "":
		element, err := p.Element(s.str("input"))
		if err != nil {
			return nil, err
		}
		if err := element.SelectAllText(); err != nil {
			return nil, err
		}
		if s.str("value") == "" {
			return "", element.Type(input.Backspace)
		}
		return s.str("value"), element.Input(s.str("value"))
	case s.str("select") != "":
		element, err := p.Element(s.str("select"))
		if err != nil {
			return nil, err
		}
		option := fmt.Sprintf("option[value=%q]", s.str("value"))
		return s.str("value"), element.Select([]string{option}, true, rod.SelectorTypeCSSSector)
	case s.str("expectAttr") != "":
		element, err := p.Element(s.str("expectAttr"))
		if err != nil {
			return nil, err
		}
		value, err := element.Attribute(s.str("attr"))
		if err != nil {
			return nil, err
		}
		if value == nil || !strings.Contains(*value, s.str("contains")) {
			got := "<missing>"
			if value != nil {
				got = *value
			}
			return nil, fmt.Errorf("attribute %s=%q does not contain %q", s.str("attr"), got, s.str("contains"))
		}
		return *value, nil
	case s.str("expectNoText") != "":
		text, err := bodyText(page)
		if err != nil {
			return nil, err
		}
		if strings.Contains(text, s.str("expectNoText")) {
			return nil, fmt.Errorf("page text unexpectedly contains %q", s.str("expectNoText"))
		}
		return s.str("expectNoText"), nil
	case s.str("eval") != "":
		result, err := page.Eval("() => (" + s.str("eval") + ")")
		if err != nil {
			return nil, err
		}
		return result.Value.Val(), nil
	case s["sleepMs"] != nil:
		value, _ := s["sleepMs"].(float64)
		time.Sleep(time.Duration(value) * time.Millisecond)
		return value, nil
	case s.str("touch") != "":
		return s.str("touch"), os.WriteFile(s.str("touch"), []byte("ok\n"), 0o644)
	case s.str("waitFile") != "":
		path := s.str("waitFile")
		return path, poll(deadline, func() (bool, error) {
			_, err := os.Stat(path)
			return err == nil, nil
		})
	default:
		return nil, fmt.Errorf("unknown step %v", map[string]any(s))
	}
}

func bodyText(page *rod.Page) (string, error) {
	result, err := page.Eval("() => document.body ? document.body.innerText : ''")
	if err != nil {
		return "", err
	}
	return result.Value.Str(), nil
}

func poll(deadline time.Time, check func() (bool, error)) error {
	var last error
	for time.Now().Before(deadline) {
		ok, err := check()
		if err != nil {
			last = err
		} else if ok {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	if last != nil {
		return fmt.Errorf("timed out: %w", last)
	}
	return errors.New("timed out")
}

func fail(page *rod.Page, index int, err error) {
	fmt.Fprintf(os.Stderr, "uiprobe: step %d failed: %v\n", index, err)
	if page != nil {
		if info, infoErr := page.Info(); infoErr == nil {
			fmt.Fprintf(os.Stderr, "uiprobe: url=%s\n", info.URL)
		}
		if text, textErr := bodyText(page); textErr == nil {
			if len(text) > 3000 {
				text = text[:3000]
			}
			fmt.Fprintf(os.Stderr, "uiprobe: body text:\n%s\n", text)
		}
	}
	os.Exit(1)
}
