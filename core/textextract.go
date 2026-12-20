package core

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
)

// MaxExtractedText caps the text sent to the AI parser (ai-api accepts 60 000 characters).
const MaxExtractedText = 60000

// maxDocxXML caps the decompressed word/document.xml (zip bomb guard).
const maxDocxXML = 20 << 20

// ErrNoText means the file holds no extractable text (a scanned PDF, for example).
var ErrNoText = errors.New("no text found in file")

// ErrUnreadable matches (errors.Is) the errors of a file the reader cannot open at all.
var ErrUnreadable = errors.New("unreadable file")

// unreadable keeps its own message ("unreadable pdf") and matches ErrUnreadable.
type unreadable string

func (e unreadable) Error() string        { return string(e) }
func (e unreadable) Is(target error) bool { return target == ErrUnreadable }

// ErrGarbledText means the extracted text is mostly symbols: the PDF's fonts were not decoded.
var ErrGarbledText = errors.New("extracted text is garbled")

// LooksGarbled reports text read with fonts the PDF reader could not decode (Chrome and Canva PDFs do this): too few
// letters among the visible characters. On production CVs the readable ones hold 87-92 % letters even with dates and
// phone numbers, the garbled ones 52-67 %, so 75 % splits them. Stray control characters are not a sign: good CVs
// carry some. Short texts are never judged.
func LooksGarbled(text string) bool {
	visible, letters := 0, 0
	for _, r := range text {
		if unicode.IsSpace(r) {
			continue
		}
		visible++
		if unicode.IsLetter(r) {
			letters++
		}
	}
	return visible >= 200 && float64(letters)/float64(visible) < 0.75
}

// ExtractText returns the plain text of an uploaded CV ("pdf" or "docx"), cut to MaxExtractedText runes.
func ExtractText(format string, data []byte) (text string, err error) {
	switch format {
	case "pdf":
		text, err = pdfPlainText(data)
	case "docx":
		text, err = docxText(data)
	default:
		return "", fmt.Errorf("unsupported format %q", format)
	}
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(markBullets(text))
	if text == "" {
		return "", ErrNoText
	}
	if r := []rune(text); len(r) > MaxExtractedText {
		text = string(r[:MaxExtractedText])
	}
	return text, nil
}

// symbolBullets are the bullets Word draws with the Symbol and Wingdings fonts, which PDFs map to the private
// use area. Only these: icon fonts (Font Awesome phone, envelope...) use other codes of the same area.
var symbolBullets = map[rune]bool{0xF0B7: true, 0xF0A7: true, 0xF0A8: true, 0xF076: true, 0xF0D8: true, 0xF0FC: true,
	0xF06E: true, 0xF0E8: true}

// isBulletGlyph reports a character CVs draw as a list marker.
func isBulletGlyph(r rune) bool {
	switch r {
	case '•', '·', '●', '○', '▪', '■', '□', '◦', '‣', '⁃', '➢', '➤', '►', '▸', '✓', '✔', '❖', '◆', '◇', '→':
		return true
	}
	return symbolBullets[r]
}

// bulletBody returns the text of a line after its list marker(s), and whether the line starts with one. A dash,
// star or plus counts only when a space follows ("-12 %" is not a bullet).
func bulletBody(line string) (string, bool) {
	t, found := strings.TrimSpace(line), false
	for t != "" {
		r, size := utf8.DecodeRuneInString(t)
		rest := t[size:]
		dash := (r == '-' || r == '*' || r == '+' || r == '–') && (rest == "" || rest[0] == ' ' || rest[0] == '\t')
		if !isBulletGlyph(r) && !dash {
			break
		}
		t, found = strings.TrimSpace(rest), true
	}
	return t, found
}

// markBullets writes every list marker at the start of a line as "- ", the one marker the AI parser is told to
// read as the CV's own bullets, so it does not take labels ("Stage d'été :") or subtitles for bullets. A marker
// alone on its line (drawn on its own baseline) goes to the next line.
func markBullets(text string) string {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	pending := false
	for _, l := range lines {
		body, ok := bulletBody(l)
		switch {
		case ok && body == "":
			pending = true
			continue
		case pending && strings.TrimSpace(l) != "":
			body, ok, pending = strings.TrimSpace(l), true, false
			if b, again := bulletBody(body); again {
				body = b
			}
		}
		if ok {
			out = append(out, "- "+body)
		} else {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

func pdfPlainText(data []byte) (text string, err error) {
	// The PDF library can panic on malformed files: turn that into an error.
	defer func() {
		if r := recover(); r != nil {
			text, err = "", unreadable("unreadable pdf")
		}
	}()
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", unreadable("unreadable pdf")
	}
	var sb strings.Builder
	for i := 1; i <= r.NumPage(); i++ {
		p := r.Page(i)
		if p.V.IsNull() {
			continue
		}
		writeRows(&sb, p.Content().Text)
		if sb.Len() > MaxExtractedText*4 {
			break
		}
	}
	return sb.String(), nil
}

// rowTolerance is how far apart (in points) two glyph baselines may be and still sit on one line.
const rowTolerance = 1.0

// writeRows writes the glyphs of one page in the order they are drawn, starting a new line when the baseline moves.
// CV generators draw in reading order, column by column, so this keeps two-column layouts apart; sorting by position
// (GetTextByRow) mixed the columns and, as it ignores the page transform, read flipped pages (FlowCV, Chrome) bottom
// line first. Glyphs often come one per Text, so a gap wider than a character is written as a space, a much wider one
// (a right-hand date column) or a jump back to the left as three.
func writeRows(sb *strings.Builder, texts []pdf.Text) {
	var line strings.Builder
	flush := func() {
		if s := strings.TrimSpace(line.String()); s != "" {
			sb.WriteString(s)
			sb.WriteByte('\n')
		}
		line.Reset()
	}
	run := 0 // glyphs drawn at the X of the previous one (a font without widths)
	for j, t := range texts {
		if j > 0 {
			prev := texts[j-1]
			switch {
			case math.Abs(t.Y-prev.Y) > rowTolerance:
				flush()
				run = 0
			case t.X == prev.X:
				run++
			case t.X < prev.X:
				line.WriteString("   ")
				run = 0
			default:
				line.WriteString(glyphGap(prev, t, run))
				run = 0
			}
		}
		line.WriteString(t.S)
	}
	flush()
}

// glyphGap returns the separator to write between two neighbouring glyphs of a line. When the width of prev is unknown,
// it and the run glyphs drawn at the same X before it are taken as half an em wide each.
func glyphGap(prev, cur pdf.Text, run int) string {
	if strings.HasSuffix(prev.S, " ") || strings.HasPrefix(cur.S, " ") {
		return ""
	}
	fs := max(prev.FontSize, 1)
	w, word := prev.W, 0.2*fs
	if w <= 0 {
		w, word = 0.5*fs*float64(run+1), 0.5*fs
	}
	switch gap := cur.X - prev.X - w; {
	case gap > 3*fs:
		return "   "
	case gap > word:
		return " "
	case run >= 3 && prev.W <= 0 && cur.S != "" && !strings.ContainsAny(cur.S[:1], ",.;:)"):
		// A string placed on its own after a run of unknown width: its true gap is unknown, keep the words apart.
		return " "
	}
	return ""
}

func docxText(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", unreadable("unreadable docx")
	}
	for _, f := range zr.File {
		if f.Name != "word/document.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", unreadable("unreadable docx")
		}
		defer rc.Close()
		return docxXMLText(io.LimitReader(rc, maxDocxXML))
	}
	return "", unreadable("unreadable docx")
}

// xmlAttr is the value of an element's attribute by local name (w:val -> "val"), "" when absent.
func xmlAttr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// docxXMLText keeps the text runs (w:t), tabs and line breaks, one line per paragraph (w:p). A list paragraph
// (numbering w:numPr, or a list style) starts with "- ": Word draws its bullet, so the text has none. A
// numbered heading style is not a list.
func docxXMLText(r io.Reader) (string, error) {
	dec := xml.NewDecoder(r)
	var sb strings.Builder
	inText := false
	list, heading, started := false, false, false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return sb.String(), nil
		}
		if err != nil {
			return "", unreadable("unreadable docx")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				sb.WriteByte('\t')
			case "br":
				sb.WriteByte('\n')
			case "numPr":
				list = true
			case "pStyle":
				style := strings.ToLower(xmlAttr(t, "val"))
				heading = heading || strings.HasPrefix(style, "heading") || strings.HasPrefix(style, "titre")
				list = list || strings.Contains(style, "list")
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				sb.WriteByte('\n')
				list, heading, started = false, false, false
			}
		case xml.CharData:
			if inText {
				if !started && list && !heading && strings.TrimSpace(string(t)) != "" {
					sb.WriteString("- ")
				}
				if strings.TrimSpace(string(t)) != "" {
					started = true
				}
				sb.Write(t)
			}
		}
	}
}
