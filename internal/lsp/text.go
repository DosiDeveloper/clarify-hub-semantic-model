package lsp

import "strings"

// positionAt convierte un offset en bytes a una Position LSP (línea y carácter
// en unidades UTF-8, 0-based).
func positionAt(text string, offset int) Position {
	if offset < 0 {
		offset = 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	line := 0
	lineStart := 0
	for i := 0; i < offset; i++ {
		if text[i] == '\n' {
			line++
			lineStart = i + 1
		}
	}
	return Position{Line: line, Character: offset - lineStart}
}

// offsetAt convierte una Position LSP en un offset en bytes.
func offsetAt(text string, pos Position) int {
	if pos.Line < 0 {
		return 0
	}
	line := 0
	lineStart := 0
	for i := 0; i < len(text); i++ {
		if line == pos.Line {
			break
		}
		if text[i] == '\n' {
			line++
			lineStart = i + 1
		}
	}
	if line < pos.Line {
		return len(text)
	}
	lineEnd := len(text)
	for i := lineStart; i < len(text); i++ {
		if text[i] == '\n' {
			lineEnd = i
			break
		}
	}
	offset := lineStart + pos.Character
	if pos.Character < 0 {
		offset = lineStart
	}
	if offset > lineEnd {
		offset = lineEnd
	}
	return offset
}

// applyChanges aplica los cambios de textDocument/didChange en orden.
func applyChanges(text string, changes []TextDocumentContentChangeEvent) string {
	for _, change := range changes {
		if change.Range == nil {
			text = change.Text
			continue
		}
		start := offsetAt(text, change.Range.Start)
		end := offsetAt(text, change.Range.End)
		if start > len(text) {
			start = len(text)
		}
		if end > len(text) {
			end = len(text)
		}
		if end < start {
			start, end = end, start
		}
		text = text[:start] + change.Text + text[end:]
	}
	return text
}

func isWordByte(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b >= 0x80
}

func isSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

// wordAt devuelve el identificador bajo (o inmediatamente antes de) offset.
func wordAt(text string, offset int) (start, end int, word string, ok bool) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	pos := offset
	if pos == len(text) || !isWordByte(text[pos]) {
		if pos > 0 && isWordByte(text[pos-1]) {
			pos--
		} else {
			return 0, 0, "", false
		}
	}
	start = pos
	for start > 0 && isWordByte(text[start-1]) {
		start--
	}
	end = pos
	for end < len(text) && isWordByte(text[end]) {
		end++
	}
	return start, end, text[start:end], true
}

// scanState resume el estado léxico al final de un prefijo del documento.
type scanState struct {
	inLineComment  bool
	inBlockComment bool
	quote          byte // '"' o '\'' si hay un literal/identificador sin cerrar
	bracket        int  // índice de '[' sin cerrar, o -1
}

// scanPrefix recorre text[:end] con las reglas léxicas de Metrx (comentarios
// //, -- y /* */, literales "...", identificadores '...' y referencias [...]).
func scanPrefix(text string, end int) scanState {
	st := scanState{bracket: -1}
	if end > len(text) {
		end = len(text)
	}
	for i := 0; i < end; i++ {
		c := text[i]
		if st.inLineComment {
			if c == '\n' {
				st.inLineComment = false
			}
			continue
		}
		if st.inBlockComment {
			if c == '*' && i+1 < end && text[i+1] == '/' {
				st.inBlockComment = false
				i++
			}
			continue
		}
		if st.quote != 0 {
			if c == st.quote {
				if i+1 < end && text[i+1] == st.quote {
					i++
					continue
				}
				st.quote = 0
			}
			continue
		}
		if st.bracket >= 0 {
			if c == ']' {
				st.bracket = -1
			}
			continue
		}
		switch {
		case (c == '/' || c == '-') && i+1 < end && text[i+1] == c:
			st.inLineComment = true
			i++
		case c == '/' && i+1 < end && text[i+1] == '*':
			st.inBlockComment = true
			i++
		case c == '"' || c == '\'':
			st.quote = c
		case c == '[':
			st.bracket = i
		}
	}
	return st
}

// identBefore devuelve el identificador (normal o entre comillas simples) que
// precede a idx, ignorando espacios en blanco intermedios.
func identBefore(text string, idx int) (name string, start int, ok bool) {
	if idx > len(text) {
		idx = len(text)
	}
	j := idx
	for j > 0 && isSpaceByte(text[j-1]) {
		j--
	}
	if j == 0 {
		return "", 0, false
	}
	if text[j-1] == '\'' {
		k := j - 2
		for k >= 0 && text[k] != '\'' {
			k--
		}
		if k < 0 {
			return "", 0, false
		}
		raw := text[k+1 : j-1]
		return strings.ReplaceAll(raw, "''", "'"), k, true
	}
	end := j
	for j > 0 && isWordByte(text[j-1]) {
		j--
	}
	if j == end {
		return "", 0, false
	}
	return text[j:end], j, true
}

// rangeAtOffset construye un rango desde offset hasta el final del
// identificador (o de un carácter UTF-8 si no es identificador).
func rangeAtOffset(text string, offset int) Range {
	if offset < 0 {
		offset = 0
	}
	if offset > len(text) {
		offset = len(text)
	}
	end := offset
	if offset < len(text) {
		if isWordByte(text[offset]) {
			for end < len(text) && isWordByte(text[end]) {
				end++
			}
		} else {
			end = offset + 1
			for end < len(text) && !isUTF8Start(text[end]) {
				end++
			}
		}
	}
	return Range{Start: positionAt(text, offset), End: positionAt(text, end)}
}

func isUTF8Start(b byte) bool {
	return b&0xC0 != 0x80
}

func firstTokenRange(text string) Range {
	i := 0
	for i < len(text) && isSpaceByte(text[i]) {
		i++
	}
	if i >= len(text) {
		return Range{Start: Position{}, End: Position{}}
	}
	r := rangeAtOffset(text, i)
	return r
}
