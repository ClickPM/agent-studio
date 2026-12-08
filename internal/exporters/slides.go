package exporters

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	xhtml "golang.org/x/net/html"
)

type deckDocument struct {
	Title  string      `json:"title"`
	Name   string      `json:"name"`
	Width  float64     `json:"width"`
	Height float64     `json:"height"`
	Slides []deckSlide `json:"slides"`
}

type deckSlide struct {
	ID           string          `json:"id"`
	Title        string          `json:"title"`
	Name         string          `json:"name"`
	HTML         json.RawMessage `json:"html"`
	HTMLFile     string          `json:"htmlFile"`
	HTMLPath     string          `json:"htmlPath"`
	File         string          `json:"file"`
	Path         string          `json:"path"`
	Src          string          `json:"src"`
	Source       string          `json:"source"`
	Component    string          `json:"component"`
	Notes        json.RawMessage `json:"notes"`
	SpeakerNotes json.RawMessage `json:"speakerNotes"`
	Styles       json.RawMessage `json:"styles"`
	CSS          string          `json:"css"`
	Props        map[string]any  `json:"props"`
}

type resolvedSlide struct {
	Title   string
	Body    []string
	Notes   string
	Styles  string
	Content string
}

func (m *Manager) exportSlides(ctx context.Context, req ExportRequest, outputPath string) error {
	switch req.Format {
	case "pptx":
		slides, err := loadSlides(req.RootDir)
		if err != nil {
			return err
		}
		return buildPPTX(outputPath, slides)
	case "html":
		return m.exportSlidesHTML(ctx, req, outputPath)
	case "pdf", "png":
		return m.exportBrowser(ctx, req, outputPath)
	case "zip":
		return zipDirectory(ctx, req.RootDir, outputPath)
	default:
		return fmt.Errorf("export: slides does not support format %q", req.Format)
	}
}

func loadSlides(root string) ([]resolvedSlide, error) {
	projectDir := filepath.Join(root, "project")
	if info, err := os.Stat(projectDir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("export: slides project directory not found: %s", projectDir)
	}
	var deck deckDocument
	if err := readJSON(filepath.Join(projectDir, "deck.json"), &deck); err != nil {
		return nil, fmt.Errorf("export: read deck.json: %w", err)
	}
	sources := deck.Slides
	if len(sources) == 0 {
		files, err := sortedFiles(filepath.Join(projectDir, "slides"), "*.dc.html")
		if err != nil {
			return nil, err
		}
		if len(files) == 0 {
			files, _ = sortedFiles(filepath.Join(projectDir, "slides"), "*.html")
		}
		for _, file := range files {
			rel, _ := filepath.Rel(root, file)
			sources = append(sources, deckSlide{Title: strings.TrimSuffix(filepath.Base(file), filepath.Ext(file)), HTMLFile: rel})
		}
	}
	if len(sources) == 0 {
		return nil, fmt.Errorf("export: deck contains no slides")
	}

	resolved := make([]resolvedSlide, 0, len(sources))
	for index, source := range sources {
		board := canvasBoard{
			ID: source.ID, Name: source.Name, Title: source.Title,
			HTML: source.HTML, HTMLFile: source.HTMLFile, HTMLPath: source.HTMLPath,
			File: source.File, Path: source.Path, Src: source.Src, Source: source.Source,
			Component: source.Component, Props: source.Props, Styles: source.Styles, CSS: source.CSS,
		}
		data, sourceDir, err := artboardHTML(root, projectDir, board)
		if err != nil {
			return nil, fmt.Errorf("export: slide %d: %w", index+1, err)
		}
		data = applyTemplateProps(data, source.Props)
		styles, fragment, err := extractFragmentHTML(root, sourceDir, data)
		if err != nil {
			return nil, fmt.Errorf("export: slide %d: %w", index+1, err)
		}
		fragment = removeHTMLTag(fragment, "iframe")
		title, body := htmlTextContent([]byte(fragment))
		explicitTitle := firstNonEmpty(source.Title, source.Name)
		if explicitTitle != "" {
			title = explicitTitle
		}
		if title == "" {
			title = fmt.Sprintf("Slide %d", index+1)
		}
		notes := firstNonEmpty(rawString(source.SpeakerNotes), rawString(source.Notes), notesObjectText(source.SpeakerNotes), notesObjectText(source.Notes))
		if fragment == "" {
			fragment = "<h1>" + escapeHTML(title) + "</h1>"
		}
		resolved = append(resolved, resolvedSlide{
			Title:   title,
			Body:    body,
			Notes:   notes,
			Styles:  joinCSS(styles, rawString(source.Styles), source.CSS),
			Content: fragment,
		})
	}
	return resolved, nil
}

func notesObjectText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" || string(raw)[0] != '{' {
		return ""
	}
	var object map[string]any
	if json.Unmarshal(raw, &object) != nil {
		return ""
	}
	for _, key := range []string{"text", "body", "content", "markdown"} {
		if value, ok := object[key].(string); ok {
			return value
		}
	}
	return ""
}

func (m *Manager) exportSlidesHTML(ctx context.Context, req ExportRequest, outputPath string) error {
	slides, err := loadSlides(req.RootDir)
	if err != nil {
		return err
	}
	projectDir := filepath.Join(req.RootDir, "project")
	title := "Presentation"
	var deck deckDocument
	if readJSON(filepath.Join(projectDir, "deck.json"), &deck) == nil {
		title = firstNonEmpty(deck.Title, deck.Name, title)
	}
	width, height := 1280.0, 720.0
	if deck.Width > 0 {
		width = deck.Width
	}
	if deck.Height > 0 {
		height = deck.Height
	}

	var b strings.Builder
	b.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\">")
	fmt.Fprintf(&b, "<title>%s</title>", escapeHTML(title))
	b.WriteString(`<style>
:root{color-scheme:dark}*{box-sizing:border-box}html,body{margin:0;width:100%;height:100%;overflow:hidden;background:#0b1020;color:#e5e7eb;font-family:Inter,ui-sans-serif,system-ui,-apple-system,"Segoe UI",sans-serif}.deck{position:relative;width:100%;height:100%;display:grid;place-items:center}.slide{display:none;position:relative;width:min(96vw,calc(96vh * 16 / 9));aspect-ratio:16/9;background:#fff;color:#111827;overflow:hidden;box-shadow:0 24px 80px rgba(0,0,0,.45)}.slide.active{display:block}.slide>h1:first-child{margin-top:.35em}.hud{position:fixed;left:16px;right:16px;bottom:12px;display:flex;justify-content:space-between;align-items:center;pointer-events:none;font-size:12px;color:#cbd5e1;opacity:.75;transition:opacity .2s}.hud.hidden{opacity:0}.progress{position:fixed;left:0;bottom:0;height:3px;background:#60a5fa;width:0;transition:width .18s ease}.help{position:fixed;inset:0;display:grid;place-items:center;background:rgba(2,6,23,.82);font-size:15px;text-align:center;padding:24px}.help[hidden]{display:none}
</style>`)
	if tokens := designTokensCSS(req.RootDir, projectDir); tokens != "" {
		b.WriteString("<style>" + strings.ReplaceAll(tokens, "</style", "<\\/style") + "</style>")
	}
	b.WriteString("</head><body><main class=\"deck\" id=\"deck\">")
	for index, slide := range slides {
		fmt.Fprintf(&b, "<section class=\"slide\" data-slide=\"%d\" aria-label=\"%s\" style=\"width:%gpx;height:%gpx;max-width:96vw;max-height:96vh\">", index+1, escapeHTML(slide.Title), width, height)
		if slide.Styles != "" {
			b.WriteString("<style>" + strings.ReplaceAll(slide.Styles, "</style", "<\\/style") + "</style>")
		}
		b.WriteString(slide.Content)
		b.WriteString("</section>")
	}
	b.WriteString(`</main><div class="hud" id="hud"><span>← → / Space · Home / End · F fullscreen · ? help</span><span id="counter"></span></div><div class="progress" id="progress"></div><div class="help" id="help" hidden><div>Keyboard navigation<br><br>← / → / Space — previous / next<br>Home / End — first / last<br>F — fullscreen<br>Esc — close help</div></div>`)
	b.WriteString(`<script>
(()=>{const slides=[...document.querySelectorAll('.slide')];const counter=document.getElementById('counter');const progress=document.getElementById('progress');const hud=document.getElementById('hud');const help=document.getElementById('help');let index=0;let hideTimer;function show(n){index=Math.max(0,Math.min(slides.length-1,n));slides.forEach((s,i)=>s.classList.toggle('active',i===index));counter.textContent=(index+1)+' / '+slides.length;progress.style.width=((index+1)/slides.length*100)+'%';window.__STUDIO_SLIDE__=index+1;hud.classList.remove('hidden');clearTimeout(hideTimer);hideTimer=setTimeout(()=>hud.classList.add('hidden'),2200)}function fullscreen(){if(!document.fullscreenElement){document.documentElement.requestFullscreen?.()}else{document.exitFullscreen?.()}}document.addEventListener('keydown',e=>{if(e.key==='ArrowRight'||e.key==='PageDown'||e.key===' '){e.preventDefault();show(index+1)}else if(e.key==='ArrowLeft'||e.key==='PageUp'){e.preventDefault();show(index-1)}else if(e.key==='Home'){show(0)}else if(e.key==='End'){show(slides.length-1)}else if(e.key.toLowerCase()==='f'){fullscreen()}else if(e.key==='?'){help.hidden=!help.hidden}else if(e.key==='Escape'){help.hidden=true}});document.addEventListener('click',e=>{if(help.hidden&&e.clientX>innerWidth*.66)show(index+1);else if(help.hidden&&e.clientX<innerWidth*.33)show(index-1)});show(0)})();
</script></body></html>`)
	return writeAtomic(outputPath, []byte(b.String()), 0o644)
}

func htmlTextContent(data []byte) (string, []string) {
	doc, err := xhtml.Parse(bytes.NewReader(data))
	if err != nil {
		return "", nil
	}
	title := ""
	if node := findFirstElement(doc, "h1"); node != nil {
		title = strings.TrimSpace(nodeText(node))
	}
	var b strings.Builder
	var walk func(*xhtml.Node)
	walk = func(node *xhtml.Node) {
		if node.Type == xhtml.ElementNode {
			switch strings.ToLower(node.Data) {
			case "script", "style":
				return
			case "br":
				b.WriteByte('\n')
				goto children
			case "h1", "h2", "h3", "h4", "h5", "h6", "p", "li", "div", "section", "article", "blockquote", "tr":
				b.WriteByte('\n')
			}
		}
		if node.Type == xhtml.TextNode {
			b.WriteString(node.Data)
		}
	children:
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
		if node.Type == xhtml.ElementNode {
			switch strings.ToLower(node.Data) {
			case "h1", "h2", "h3", "h4", "h5", "h6", "p", "li", "div", "section", "article", "blockquote", "tr":
				b.WriteByte('\n')
			}
		}
	}
	walk(doc)
	lines := normalizeTextLines(b.String())
	return title, lines
}

func nodeText(node *xhtml.Node) string {
	var b strings.Builder
	var walk func(*xhtml.Node)
	walk = func(current *xhtml.Node) {
		if current.Type == xhtml.TextNode {
			b.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return b.String()
}

func normalizeTextLines(text string) []string {
	raw := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		line = strings.Join(strings.Fields(line), " ")
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func buildPPTX(outputPath string, slides []resolvedSlide) error {
	if len(slides) == 0 {
		return fmt.Errorf("export: cannot create a presentation with no slides")
	}
	parts := map[string][]byte{
		"[Content_Types].xml":                          pptxContentTypes(len(slides)),
		"_rels/.rels":                                  rootRelationships(false),
		"ppt/presentation.xml":                         pptxPresentation(len(slides)),
		"ppt/_rels/presentation.xml.rels":              pptxPresentationRels(len(slides)),
		"ppt/slideMasters/slideMaster1.xml":            pptxSlideMaster(),
		"ppt/slideMasters/_rels/slideMaster1.xml.rels": pptxMasterRels(),
		"ppt/slideLayouts/slideLayout1.xml":            pptxSlideLayout(),
		"ppt/slideLayouts/_rels/slideLayout1.xml.rels": xmlBytes(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="` + relNS + `"><Relationship Id="rId1" Type="` + rNS + `/slideMaster" Target="../slideMasters/slideMaster1.xml"/></Relationships>`),
		"ppt/theme/theme1.xml":                         pptxTheme(),
		"ppt/notesMasters/notesMaster1.xml":            pptxNotesMaster(),
		"ppt/notesMasters/_rels/notesMaster1.xml.rels": xmlBytes(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="` + relNS + `"><Relationship Id="rId1" Type="` + rNS + `/theme" Target="../theme/theme1.xml"/></Relationships>`),
		"docProps/core.xml":                            coreProperties("Artifact Studio Presentation"),
		"docProps/app.xml":                             appProperties(false, len(slides)),
	}
	for index, slide := range slides {
		number := index + 1
		parts[fmt.Sprintf("ppt/slides/slide%d.xml", number)] = pptxSlide(slide)
		parts[fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", number)] = pptxSlideRels(number)
		parts[fmt.Sprintf("ppt/notesSlides/notesSlide%d.xml", number)] = pptxNotesSlide(slide)
		parts[fmt.Sprintf("ppt/notesSlides/_rels/notesSlide%d.xml.rels", number)] = pptxNotesRels(number)
	}
	return writeOOXML(outputPath, parts)
}

func pptxContentTypes(slideCount int) []byte {
	var b strings.Builder
	b.WriteString(xmlHeader)
	b.WriteString(`<Types xmlns="` + ctNS + `">`)
	b.WriteString(`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>`)
	overrides := [][2]string{
		{"/ppt/presentation.xml", "application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"},
		{"/ppt/slideMasters/slideMaster1.xml", "application/vnd.openxmlformats-officedocument.presentationml.slideMaster+xml"},
		{"/ppt/slideLayouts/slideLayout1.xml", "application/vnd.openxmlformats-officedocument.presentationml.slideLayout+xml"},
		{"/ppt/theme/theme1.xml", "application/vnd.openxmlformats-officedocument.theme+xml"},
		{"/ppt/notesMasters/notesMaster1.xml", "application/vnd.openxmlformats-officedocument.presentationml.notesMaster+xml"},
		{"/docProps/core.xml", "application/vnd.openxmlformats-package.core-properties+xml"},
		{"/docProps/app.xml", "application/vnd.openxmlformats-officedocument.extended-properties+xml"},
	}
	for index := 1; index <= slideCount; index++ {
		overrides = append(overrides,
			[2]string{fmt.Sprintf("/ppt/slides/slide%d.xml", index), "application/vnd.openxmlformats-officedocument.presentationml.slide+xml"},
			[2]string{fmt.Sprintf("/ppt/notesSlides/notesSlide%d.xml", index), "application/vnd.openxmlformats-officedocument.presentationml.notesSlide+xml"},
		)
	}
	for _, override := range overrides {
		fmt.Fprintf(&b, `<Override PartName="%s" ContentType="%s"/>`, override[0], override[1])
	}
	b.WriteString(`</Types>`)
	return xmlBytes(b.String())
}

func rootRelationships(word bool) []byte {
	officeType := rNS + "/officeDocument"
	if word {
		officeType = rNS + "/officeDocument"
	}
	return xmlBytes(`<Relationships xmlns="` + relNS + `"><Relationship Id="rId1" Type="` + officeType + `" Target="` + map[bool]string{true: "word/document.xml", false: "ppt/presentation.xml"}[word] + `"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/><Relationship Id="rId3" Type="` + rNS + `/extended-properties" Target="docProps/app.xml"/></Relationships>`)
}

func pptxPresentation(slideCount int) []byte {
	var b strings.Builder
	b.WriteString(xmlHeader)
	fmt.Fprintf(&b, `<p:presentation xmlns:a="%s" xmlns:r="%s" xmlns:p="%s">`, aNS, rNS, pNS)
	b.WriteString(`<p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst><p:sldIdLst>`)
	for index := 1; index <= slideCount; index++ {
		fmt.Fprintf(&b, `<p:sldId id="%d" r:id="rId%d"/>`, 255+index, index+1)
	}
	b.WriteString(`</p:sldIdLst><p:sldSz cx="12192000" cy="6858000" type="screen16x9"/><p:notesSz cx="6858000" cy="9144000"/></p:presentation>`)
	return xmlBytes(b.String())
}

func pptxPresentationRels(slideCount int) []byte {
	var b strings.Builder
	b.WriteString(xmlHeader)
	b.WriteString(`<Relationships xmlns="` + relNS + `">`)
	b.WriteString(`<Relationship Id="rId1" Type="` + rNS + `/slideMaster" Target="slideMasters/slideMaster1.xml"/>`)
	for index := 1; index <= slideCount; index++ {
		fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="%s/slide" Target="slides/slide%d.xml"/>`, index+1, rNS, index)
	}
	b.WriteString(`</Relationships>`)
	return xmlBytes(b.String())
}

func pptxSlideMaster() []byte {
	return xmlBytes(xmlHeader + `<p:sldMaster xmlns:a="` + aNS + `" xmlns:r="` + rNS + `" xmlns:p="` + pNS + `"><p:cSld><p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr></p:spTree></p:cSld><p:clrMap accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" bg1="lt1" bg2="lt2" folHlink="folHlink" hlink="hlink" tx1="dk1" tx2="dk2"/><p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst></p:sldMaster>`)
}

func pptxMasterRels() []byte {
	return xmlBytes(xmlHeader + `<Relationships xmlns="` + relNS + `"><Relationship Id="rId1" Type="` + rNS + `/slideLayout" Target="../slideLayouts/slideLayout1.xml"/><Relationship Id="rId2" Type="` + rNS + `/theme" Target="../theme/theme1.xml"/></Relationships>`)
}

func pptxSlideLayout() []byte {
	return xmlBytes(xmlHeader + `<p:sldLayout xmlns:a="` + aNS + `" xmlns:r="` + rNS + `" xmlns:p="` + pNS + `" type="blank" preserve="1"><p:cSld name="Blank"><p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr></p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:sldLayout>`)
}

func pptxSlide(slide resolvedSlide) []byte {
	var b strings.Builder
	b.WriteString(xmlHeader)
	b.WriteString(`<p:sld xmlns:a="` + aNS + `" xmlns:r="` + rNS + `" xmlns:p="` + pNS + `"><p:cSld><p:spTree>`)
	b.WriteString(pptxGroupShapeStart())
	if slide.Title != "" {
		fmt.Fprintf(&b, `<p:sp><p:nvSpPr><p:cNvPr id="2" name="Title"/><p:cNvSpPr txBox="1"/><p:nvPr/></p:nvSpPr><p:spPr><a:xfrm><a:off x="700000" y="420000"/><a:ext cx="10792000" cy="1000000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr><p:txBody><a:bodyPr wrap="square"/><a:lstStyle/><a:p><a:pPr algn="l"/><a:r><a:rPr lang="en-US" sz="4000" b="1"/><a:t>%s</a:t></a:r><a:endParaRPr lang="en-US" sz="4000"/></a:p></p:txBody></p:sp>`, xmlEscape(slide.Title))
	}
	if len(slide.Body) > 0 {
		b.WriteString(`<p:sp><p:nvSpPr><p:cNvPr id="3" name="Content"/><p:cNvSpPr txBox="1"/><p:nvPr/></p:nvSpPr><p:spPr><a:xfrm><a:off x="700000" y="1600000"/><a:ext cx="10792000" cy="4600000"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr><p:txBody><a:bodyPr wrap="square" lIns="0" tIns="0" rIns="0" bIns="0"/><a:lstStyle/>`)
		for _, line := range slide.Body {
			fmt.Fprintf(&b, `<a:p><a:pPr marL="0" indent="0"/><a:r><a:rPr lang="en-US" sz="2000"/><a:t>%s</a:t></a:r><a:endParaRPr lang="en-US" sz="2000"/></a:p>`, xmlEscape(line))
		}
		b.WriteString(`</p:txBody></p:sp>`)
	}
	b.WriteString(`</p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:sld>`)
	return xmlBytes(b.String())
}

func pptxGroupShapeStart() string {
	return `<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>`
}

func pptxSlideRels(number int) []byte {
	return xmlBytes(fmt.Sprintf(xmlHeader+`<Relationships xmlns="%s"><Relationship Id="rId1" Type="%s/slideLayout" Target="../slideLayouts/slideLayout1.xml"/><Relationship Id="rId2" Type="%s/notesSlide" Target="../notesSlides/notesSlide%d.xml"/></Relationships>`, relNS, rNS, rNS, number))
}

func pptxNotesSlide(slide resolvedSlide) []byte {
	notes := slide.Notes
	if notes == "" {
		notes = slide.Title
	}
	return xmlBytes(xmlHeader + `<p:notes xmlns:a="` + aNS + `" xmlns:r="` + rNS + `" xmlns:p="` + pNS + `"><p:cSld><p:spTree>` + pptxGroupShapeStart() + `<p:sp><p:nvSpPr><p:cNvPr id="2" name="Notes Placeholder 1"/><p:cNvSpPr txBox="1"/><p:nvPr><p:ph type="body" idx="1"/></p:nvPr></p:nvSpPr><p:spPr/><p:txBody><a:bodyPr/><a:lstStyle/><a:p><a:r><a:rPr lang="en-US" sz="1200"/><a:t>` + xmlEscape(notes) + `</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld><p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr></p:notes>`)
}

func pptxNotesRels(number int) []byte {
	return xmlBytes(fmt.Sprintf(xmlHeader+`<Relationships xmlns="%s"><Relationship Id="rId1" Type="%s/notesMaster" Target="../notesMasters/notesMaster1.xml"/><Relationship Id="rId2" Type="%s/slide" Target="../slides/slide%d.xml"/></Relationships>`, relNS, rNS, rNS, number))
}

func pptxNotesMaster() []byte {
	return xmlBytes(xmlHeader + `<p:notesMaster xmlns:a="` + aNS + `" xmlns:r="` + rNS + `" xmlns:p="` + pNS + `"><p:cSld><p:spTree>` + pptxGroupShapeStart() + `</p:spTree></p:cSld><p:clrMap accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" bg1="lt1" bg2="lt2" folHlink="folHlink" hlink="hlink" tx1="dk1" tx2="dk2"/><p:notesStyle><a:lvl1pPr marL="0" indent="0"><a:buNone/><a:defRPr sz="1200"/></a:lvl1pPr></p:notesStyle></p:notesMaster>`)
}

func pptxTheme() []byte {
	return xmlBytes(xmlHeader + `<a:theme xmlns:a="` + aNS + `" name="Artifact Studio"><a:themeElements><a:clrScheme name="Artifact Studio"><a:dk1><a:sysClr val="windowText" lastClr="000000"/></a:dk1><a:lt1><a:sysClr val="window" lastClr="FFFFFF"/></a:lt1><a:dk2><a:srgbClr val="172033"/></a:dk2><a:lt2><a:srgbClr val="F1F5F9"/></a:lt2><a:accent1><a:srgbClr val="2563EB"/></a:accent1><a:accent2><a:srgbClr val="0D9488"/></a:accent2><a:accent3><a:srgbClr val="F59E0B"/></a:accent3><a:accent4><a:srgbClr val="DC2626"/></a:accent4><a:accent5><a:srgbClr val="7C3AED"/></a:accent5><a:accent6><a:srgbClr val="0891B2"/></a:accent6><a:hlink><a:srgbClr val="2563EB"/></a:hlink><a:folHlink><a:srgbClr val="7C3AED"/></a:folHlink></a:clrScheme><a:fontScheme name="Artifact Studio"><a:majorFont><a:latin typeface="Aptos Display"/><a:ea typeface=""/><a:cs typeface=""/></a:majorFont><a:minorFont><a:latin typeface="Aptos"/><a:ea typeface=""/><a:cs typeface=""/></a:minorFont></a:fontScheme><a:fmtScheme name="Artifact Studio"><a:fillStyleLst><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:fillStyleLst><a:lnStyleLst><a:ln w="6350"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:prstDash val="solid"/></a:ln><a:ln w="12700"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:prstDash val="solid"/></a:ln><a:ln w="19050"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:prstDash val="solid"/></a:ln></a:lnStyleLst><a:effectStyleLst><a:effectStyle><a:effectLst/></a:effectStyle><a:effectStyle><a:effectLst/></a:effectStyle><a:effectStyle><a:effectLst/></a:effectStyle></a:effectStyleLst><a:bgFillStyleLst><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:bgFillStyleLst></a:fmtScheme></a:themeElements></a:theme>`)
}

func coreProperties(title string) []byte {
	return xmlBytes(xmlHeader + `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance"><dc:title>` + xmlEscape(title) + `</dc:title><dc:creator>Artifact Studio</dc:creator><cp:lastModifiedBy>Artifact Studio</cp:lastModifiedBy></cp:coreProperties>`)
}

func appProperties(word bool, count int) []byte {
	application := "Artifact Studio"
	if word {
		application = "Artifact Studio Docs"
	}
	var b strings.Builder
	b.WriteString(xmlHeader)
	b.WriteString(`<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties" xmlns:vt="http://schemas.openxmlformats.org/officeDocument/2006/docPropsVTypes"><Application>`)
	b.WriteString(application)
	b.WriteString(`</Application>`)
	if !word {
		b.WriteString(`<Slides>` + fmt.Sprint(count) + `</Slides>`)
	}
	b.WriteString(`</Properties>`)
	return xmlBytes(b.String())
}

// parseOOXMLXML is used by tests and provides a strict parse check for package
// parts without introducing an XML schema dependency.
func parseOOXMLXML(data []byte, dst any) error {
	return xml.Unmarshal(data, dst)
}
