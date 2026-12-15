package core

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/cloudwego/eino-ext/components/document/transformer/splitter/markdown"
	"github.com/cloudwego/eino-ext/components/document/transformer/splitter/recursive"
	"github.com/cloudwego/eino/schema"
	"github.com/ledongthuc/pdf"
	"github.com/xuri/excelize/v2"
)

var markupTag = regexp.MustCompile(`<[^>]+>`)

func ExtractKnowledgeText(filename string, data []byte) (string, error) {
	ext := strings.ToLower(filepath.Ext(filename))
	switch ext {
	case ".pdf":
		r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return "", fmt.Errorf("parse PDF: %w", err)
		}
		plain, err := r.GetPlainText()
		if err != nil {
			return "", fmt.Errorf("extract PDF text: %w", err)
		}
		b, err := io.ReadAll(io.LimitReader(plain, 64<<20))
		if err != nil {
			return "", err
		}
		return cleanText(string(b)), nil
	case ".xlsx":
		return extractSpreadsheetXML(data)
	case ".docx", ".pptx", ".odt", ".odp", ".ods":
		return extractOfficeXML(data)
	case ".html", ".htm", ".xml":
		return cleanText(string(data)), nil
	default:
		if !utf8.Valid(data) {
			return "", fmt.Errorf("unsupported binary document %s", ext)
		}
		return cleanText(string(data)), nil
	}
}

// SpreadsheetRows reads displayed cell values from an Excel (.xlsx) workbook
// using excelize/v2, handling shared strings, inline strings and merged cells
// while preserving column alignment. For minimal worksheet-only OOXML archives
// (without workbook metadata), it falls back to reading xl/worksheets directly.
func SpreadsheetRows(data []byte) ([][]string, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		if rows, fbErr := minimalSpreadsheetRows(data); fbErr == nil {
			return rows, nil
		}
		return nil, fmt.Errorf("open spreadsheet: %w", err)
	}
	defer func() { _ = f.Close() }()

	var rows [][]string
	for _, sheet := range f.GetSheetList() {
		sheetRows, err := f.GetRows(sheet)
		if err != nil {
			return nil, fmt.Errorf("read spreadsheet sheet %s: %w", sheet, err)
		}
		for _, row := range sheetRows {
			if len(row) == 0 {
				continue
			}
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return nil, errors.New("spreadsheet contains no worksheet rows")
	}
	return rows, nil
}

func minimalSpreadsheetRows(data []byte) ([][]string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	var shared []string
	var sheets []*zip.File
	for _, f := range zr.File {
		name := strings.ToLower(f.Name)
		switch {
		case name == "xl/sharedstrings.xml":
			r, err := f.Open()
			if err != nil {
				return nil, err
			}
			b, err := io.ReadAll(io.LimitReader(r, 32<<20))
			_ = r.Close()
			if err != nil {
				return nil, err
			}
			var sst struct {
				Items []struct {
					T string `xml:"t"`
					R []struct {
						T string `xml:"t"`
					} `xml:"r"`
				} `xml:"si"`
			}
			if err := xml.Unmarshal(b, &sst); err != nil {
				return nil, err
			}
			for _, item := range sst.Items {
				if item.T != "" {
					shared = append(shared, item.T)
				} else {
					var sb strings.Builder
					for _, run := range item.R {
						sb.WriteString(run.T)
					}
					shared = append(shared, sb.String())
				}
			}
		case strings.HasPrefix(name, "xl/worksheets/") && strings.HasSuffix(name, ".xml"):
			sheets = append(sheets, f)
		}
	}
	sort.Slice(sheets, func(i, j int) bool { return sheets[i].Name < sheets[j].Name })
	var rows [][]string
	for _, f := range sheets {
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(r, 32<<20))
		_ = r.Close()
		if err != nil {
			return nil, err
		}
		var ws struct {
			Rows []struct {
				Cells []struct {
					Ref string `xml:"r,attr"`
					T   string `xml:"t,attr"`
					V   string `xml:"v"`
					IS  struct {
						T string `xml:"t"`
					} `xml:"is"`
				} `xml:"c"`
			} `xml:"sheetData>row"`
		}
		if err := xml.Unmarshal(b, &ws); err != nil {
			return nil, err
		}
		for _, row := range ws.Rows {
			vals := make([]string, 0, len(row.Cells))
			for idx, c := range row.Cells {
				col := idx
				if refCol := colIndex(c.Ref); refCol >= 0 {
					col = refCol
				}
				for len(vals) <= col {
					vals = append(vals, "")
				}
				switch {
				case strings.EqualFold(c.T, "s"):
					if si, err := strconv.Atoi(strings.TrimSpace(c.V)); err == nil && si >= 0 && si < len(shared) {
						vals[col] = shared[si]
					}
				case strings.EqualFold(c.T, "inlineStr"):
					vals[col] = c.IS.T
				default:
					vals[col] = c.V
				}
			}
			if len(vals) > 0 {
				rows = append(rows, vals)
			}
		}
	}
	if len(rows) == 0 {
		return nil, errors.New("no rows")
	}
	return rows, nil
}

func colIndex(ref string) int {
	idx, found := 0, false
	for _, ch := range strings.TrimSpace(ref) {
		if ch < 'A' || ch > 'Z' {
			break
		}
		found = true
		idx = idx*26 + int(ch-'A'+1)
	}
	if !found {
		return -1
	}
	return idx - 1
}

func extractSpreadsheetXML(data []byte) (string, error) {
	rows, err := SpreadsheetRows(data)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, row := range rows {
		values := make([]string, len(row))
		hasValue := false
		for index, value := range row {
			values[index] = strings.TrimSpace(value)
			if values[index] != "" {
				hasValue = true
			}
		}
		if hasValue {
			lines = append(lines, strings.TrimSpace(strings.Join(values, "\t")))
		}
	}
	text := strings.TrimSpace(strings.Join(lines, "\n"))
	if text == "" {
		return "", errors.New("document contains no extractable text")
	}
	return cleanText(text), nil
}

func extractOfficeXML(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("open office document: %w", err)
	}
	files := append([]*zip.File(nil), zr.File...)
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	var out strings.Builder
	for _, f := range files {
		name := strings.ToLower(f.Name)
		if !strings.HasSuffix(name, ".xml") || !(strings.HasPrefix(name, "word/") || strings.HasPrefix(name, "ppt/slides/") || strings.HasPrefix(name, "content.xml")) {
			continue
		}
		r, openErr := f.Open()
		if openErr != nil {
			return "", openErr
		}
		b, readErr := io.ReadAll(io.LimitReader(r, 32<<20))
		_ = r.Close()
		if readErr != nil {
			return "", readErr
		}
		out.WriteString(cleanText(string(b)))
		out.WriteByte('\n')
	}
	text := strings.TrimSpace(out.String())
	if text == "" {
		return "", fmt.Errorf("document contains no extractable text")
	}
	return text, nil
}

func cleanText(s string) string {
	s = strings.NewReplacer("</p>", "\n", "</w:p>", "\n", "</a:p>", "\n", "<br>", "\n", "<br/>", "\n").Replace(s)
	s = html.UnescapeString(markupTag.ReplaceAllString(s, " "))
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.Join(strings.Fields(line), " ")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

type KnowledgeTextChunk struct {
	Index          int
	StartChar      int
	EndChar        int
	CharacterCount int
	OverlapChars   int
	Text           string
}

// ChunkKnowledgeTextDetailed splits extracted text semantically using Eino's
// Markdown header splitter and Recursive character splitter (default 500 runes,
// 80 overlap to fit cross-encoder rerankers), falling back to rune windowing
// when a segment has no natural separator. Exact rune offsets in the trimmed
// source text are preserved for inspection and persistence invariants.
func ChunkKnowledgeTextDetailed(text string, size, overlap int) []KnowledgeTextChunk {
	if size <= 0 {
		size = KnowledgeChunkSize
	}
	if overlap < 0 || overlap >= size {
		overlap = min(KnowledgeChunkOverlap, max(0, size/5))
	}
	trimmed := strings.TrimSpace(text)
	sourceRunes := []rune(trimmed)
	if len(sourceRunes) == 0 {
		return nil
	}
	if len(sourceRunes) <= size {
		return []KnowledgeTextChunk{{
			Index:          1,
			StartChar:      0,
			EndChar:        len(sourceRunes),
			CharacterCount: len(sourceRunes),
			OverlapChars:   0,
			Text:           trimmed,
		}}
	}

	rawSegments := splitWithEino(trimmed, size, overlap)
	if len(rawSegments) == 0 {
		return chunkByRuneWindow(sourceRunes, size, overlap)
	}

	// Map each semantic segment back to exact rune offsets in sourceRunes so
	// StartChar/EndChar/OverlapChars invariants hold strictly.
	out := make([]KnowledgeTextChunk, 0, len(rawSegments))
	searchFrom := 0
	prevEnd := 0
	for _, seg := range rawSegments {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		segRunes := []rune(seg)
		if len(segRunes) > size {
			// Ensure no oversized segment exceeds the configured chunk budget.
			subChunks := chunkByRuneWindow(segRunes, size, overlap)
			for _, sub := range subChunks {
				if c, nextFrom, ok := locateChunk(sourceRunes, sub.Text, searchFrom, prevEnd, len(out)+1); ok {
					out = append(out, c)
					searchFrom = nextFrom
					prevEnd = c.EndChar
				}
			}
			continue
		}
		if c, nextFrom, ok := locateChunk(sourceRunes, seg, searchFrom, prevEnd, len(out)+1); ok {
			out = append(out, c)
			searchFrom = nextFrom
			prevEnd = c.EndChar
		}
	}
	if len(out) == 0 {
		return chunkByRuneWindow(sourceRunes, size, overlap)
	}
	return out
}

func splitWithEino(text string, size, overlap int) []string {
	ctx := context.Background()
	docs := []*schema.Document{{Content: text}}

	// Stage 1: Markdown header-aware splitting when Markdown headings are present.
	if strings.Contains(text, "# ") || strings.Contains(text, "## ") {
		if mdSplitter, err := markdown.NewHeaderSplitter(ctx, &markdown.HeaderConfig{
			Headers: map[string]string{
				"#":    "h1",
				"##":   "h2",
				"###":  "h3",
				"####": "h4",
			},
			TrimHeaders: false,
		}); err == nil {
			if splitDocs, err := mdSplitter.Transform(ctx, docs); err == nil && len(splitDocs) > 0 {
				docs = splitDocs
			}
		}
	}

	// Stage 2: Recursive semantic splitting on paragraphs, table rows and Chinese/ASCII punctuation.
	recSplitter, err := recursive.NewSplitter(ctx, &recursive.Config{
		ChunkSize:   size,
		OverlapSize: overlap,
		Separators:  []string{"\n\n", "\n", "。", "！", "？", "；", ".", "!", "?", " "},
		LenFunc:     utf8.RuneCountInString,
		KeepType:    recursive.KeepTypeEnd,
	})
	if err != nil {
		return nil
	}
	splitDocs, err := recSplitter.Transform(ctx, docs)
	if err != nil || len(splitDocs) == 0 {
		return nil
	}
	segments := make([]string, 0, len(splitDocs))
	for _, d := range splitDocs {
		if d != nil && strings.TrimSpace(d.Content) != "" {
			segments = append(segments, d.Content)
		}
	}
	return segments
}

func locateChunk(source []rune, seg string, searchFrom, prevEnd, index int) (KnowledgeTextChunk, int, bool) {
	needle := []rune(seg)
	if len(needle) == 0 {
		return KnowledgeTextChunk{}, searchFrom, false
	}
	// Allow overlap lookup slightly behind searchFrom so overlapping segments align accurately.
	lookFrom := max(0, min(searchFrom, prevEnd-len(needle)))
	pos := indexRunes(source, needle, lookFrom)
	if pos < 0 {
		pos = indexRunes(source, needle, 0)
	}
	if pos < 0 {
		return KnowledgeTextChunk{}, searchFrom, false
	}
	end := pos + len(needle)
	overlapChars := 0
	if prevEnd > pos {
		overlapChars = min(prevEnd, end) - pos
	}
	return KnowledgeTextChunk{
		Index:          index,
		StartChar:      pos,
		EndChar:        end,
		CharacterCount: len(needle),
		OverlapChars:   overlapChars,
		Text:           string(source[pos:end]),
	}, pos + 1, true
}

func indexRunes(haystack, needle []rune, start int) int {
	if len(needle) == 0 || start < 0 || start+len(needle) > len(haystack) {
		return -1
	}
	limit := len(haystack) - len(needle)
	for i := start; i <= limit; i++ {
		if haystack[i] != needle[0] {
			continue
		}
		match := true
		for j := 1; j < len(needle); j++ {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

func chunkByRuneWindow(r []rune, size, overlap int) []KnowledgeTextChunk {
	out := []KnowledgeTextChunk{}
	previousRawEnd := 0
	for start := 0; start < len(r); {
		rawEnd := start + size
		if rawEnd > len(r) {
			rawEnd = len(r)
		}
		contentStart, contentEnd := start, rawEnd
		for contentStart < contentEnd && unicode.IsSpace(r[contentStart]) {
			contentStart++
		}
		for contentEnd > contentStart && unicode.IsSpace(r[contentEnd-1]) {
			contentEnd--
		}
		if contentStart < contentEnd {
			overlapChars := 0
			if previousRawEnd > contentStart {
				overlapChars = min(previousRawEnd, contentEnd) - contentStart
			}
			out = append(out, KnowledgeTextChunk{
				Index:          len(out) + 1,
				StartChar:      contentStart,
				EndChar:        contentEnd,
				CharacterCount: contentEnd - contentStart,
				OverlapChars:   overlapChars,
				Text:           string(r[contentStart:contentEnd]),
			})
		}
		if rawEnd == len(r) {
			break
		}
		previousRawEnd = rawEnd
		start = rawEnd - overlap
	}
	return out
}
