package exporters

import (
	"archive/zip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

const (
	xmlHeader = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`
	pNS       = "http://schemas.openxmlformats.org/presentationml/2006/main"
	aNS       = "http://schemas.openxmlformats.org/drawingml/2006/main"
	rNS       = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	wNS       = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	relNS     = "http://schemas.openxmlformats.org/package/2006/relationships"
	ctNS      = "http://schemas.openxmlformats.org/package/2006/content-types"
)

func writeOOXML(path string, parts map[string][]byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".ooxml-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	writer := zip.NewWriter(tmp)
	keys := make([]string, 0, len(parts))
	for key := range parts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		header := &zip.FileHeader{Name: key, Method: zip.Deflate}
		header.SetModTime(zipHeaderTime)
		part, err := writer.CreateHeader(header)
		if err != nil {
			writer.Close()
			tmp.Close()
			return err
		}
		if _, err := part.Write(parts[key]); err != nil {
			writer.Close()
			tmp.Close()
			return err
		}
	}
	if err := writer.Close(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return replaceFile(tmpName, path)
}

// zipHeaderTime is a fixed valid ZIP timestamp, making exports reproducible.
// It is replaced by file metadata in generic artifact ZIPs; OOXML package parts
// do not carry meaningful filesystem dates.
var zipHeaderTime = time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC)

func xmlEscape(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&apos;")
		default:
			if r == '\t' || r == '\n' || r == '\r' || r == ' ' || unicode.IsPrint(r) {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func xmlBytes(value string) []byte {
	if strings.HasPrefix(value, xmlHeader) {
		return []byte(value)
	}
	return []byte(xmlHeader + value)
}
