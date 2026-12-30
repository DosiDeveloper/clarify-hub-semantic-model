package metrx

import (
	"fmt"
	"strings"

	"github.com/dosideveloper/semantic-engine/internal/errs"
)

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokNumber
	tokString
	tokIdent
	tokQuotedIdent
	tokBracketIdent
	tokLParen
	tokRParen
	tokLBrace
	tokRBrace
	tokComma
	tokPlus
	tokMinus
	tokStar
	tokSlash
	tokAmp
	tokEq
	tokNe
	tokLt
	tokLe
	tokGt
	tokGe
	tokAnd
	tokOr
)

type token struct {
	kind tokenKind
	text string // texto original (para ident/number) o valor desescapado
	pos  Pos
}

func (t token) isWord(word string) bool {
	return t.kind == tokIdent && strings.EqualFold(t.text, word)
}

func parseError(pos Pos, format string, args ...any) *errs.Error {
	msg := fmt.Sprintf("Metrx: línea %d, columna %d: %s", pos.Line, pos.Column, fmt.Sprintf(format, args...))
	return errs.New(errs.CodeParseError, msg).WithDetails(map[string]any{
		"line":   pos.Line,
		"column": pos.Column,
		"offset": pos.Offset,
	})
}

func lex(src string) ([]token, error) {
	var tokens []token
	i := 0
	line, col := 1, 1
	n := len(src)

	pos := func() Pos { return Pos{Offset: i, Line: line, Column: col} }
	advance := func() byte {
		ch := src[i]
		i++
		if ch == '\n' {
			line++
			col = 1
		} else {
			col++
		}
		return ch
	}

	for i < n {
		ch := src[i]
		// Espacios
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
			advance()
			continue
		}
		// Comentarios // y --
		if (ch == '/' && i+1 < n && src[i+1] == '/') || (ch == '-' && i+1 < n && src[i+1] == '-') {
			for i < n && src[i] != '\n' {
				advance()
			}
			continue
		}
		// Comentario /* ... */
		if ch == '/' && i+1 < n && src[i+1] == '*' {
			start := pos()
			advance()
			advance()
			closed := false
			for i < n {
				if src[i] == '*' && i+1 < n && src[i+1] == '/' {
					advance()
					advance()
					closed = true
					break
				}
				advance()
			}
			if !closed {
				return nil, parseError(start, "comentario /* sin cerrar")
			}
			continue
		}

		start := pos()
		switch ch {
		case '(':
			advance()
			tokens = append(tokens, token{kind: tokLParen, text: "(", pos: start})
		case ')':
			advance()
			tokens = append(tokens, token{kind: tokRParen, text: ")", pos: start})
		case '{':
			advance()
			tokens = append(tokens, token{kind: tokLBrace, text: "{", pos: start})
		case '}':
			advance()
			tokens = append(tokens, token{kind: tokRBrace, text: "}", pos: start})
		case ',':
			advance()
			tokens = append(tokens, token{kind: tokComma, text: ",", pos: start})
		case '+':
			advance()
			tokens = append(tokens, token{kind: tokPlus, text: "+", pos: start})
		case '-':
			advance()
			tokens = append(tokens, token{kind: tokMinus, text: "-", pos: start})
		case '*':
			advance()
			tokens = append(tokens, token{kind: tokStar, text: "*", pos: start})
		case '/':
			advance()
			tokens = append(tokens, token{kind: tokSlash, text: "/", pos: start})
		case '&':
			advance()
			if i < n && src[i] == '&' {
				advance()
				tokens = append(tokens, token{kind: tokAnd, text: "&&", pos: start})
			} else {
				tokens = append(tokens, token{kind: tokAmp, text: "&", pos: start})
			}
		case '|':
			if i+1 < n && src[i+1] == '|' {
				advance()
				advance()
				tokens = append(tokens, token{kind: tokOr, text: "||", pos: start})
			} else {
				return nil, parseError(start, "operador '|' inválido (usa ||)")
			}
		case '=':
			advance()
			if i < n && src[i] == '=' {
				advance()
			}
			tokens = append(tokens, token{kind: tokEq, text: "=", pos: start})
		case '!':
			if i+1 < n && src[i+1] == '=' {
				advance()
				advance()
				tokens = append(tokens, token{kind: tokNe, text: "<>", pos: start})
			} else {
				return nil, parseError(start, "operador '!' inválido (usa <> o !=)")
			}
		case '<':
			advance()
			if i < n && src[i] == '=' {
				advance()
				tokens = append(tokens, token{kind: tokLe, text: "<=", pos: start})
			} else if i < n && src[i] == '>' {
				advance()
				tokens = append(tokens, token{kind: tokNe, text: "<>", pos: start})
			} else {
				tokens = append(tokens, token{kind: tokLt, text: "<", pos: start})
			}
		case '>':
			advance()
			if i < n && src[i] == '=' {
				advance()
				tokens = append(tokens, token{kind: tokGe, text: ">=", pos: start})
			} else {
				tokens = append(tokens, token{kind: tokGt, text: ">", pos: start})
			}
		case '"':
			advance()
			var sb strings.Builder
			closed := false
			for i < n {
				c := advance()
				if c == '"' {
					if i < n && src[i] == '"' {
						advance()
						sb.WriteByte('"')
						continue
					}
					closed = true
					break
				}
				sb.WriteByte(c)
			}
			if !closed {
				return nil, parseError(start, "literal de texto sin cerrar")
			}
			tokens = append(tokens, token{kind: tokString, text: sb.String(), pos: start})
		case '\'':
			advance()
			var sb strings.Builder
			closed := false
			for i < n {
				c := advance()
				if c == '\'' {
					if i < n && src[i] == '\'' {
						advance()
						sb.WriteByte('\'')
						continue
					}
					closed = true
					break
				}
				sb.WriteByte(c)
			}
			if !closed {
				return nil, parseError(start, "identificador entre comillas sin cerrar")
			}
			tokens = append(tokens, token{kind: tokQuotedIdent, text: sb.String(), pos: start})
		case '[':
			advance()
			var sb strings.Builder
			closed := false
			for i < n {
				c := advance()
				if c == ']' {
					closed = true
					break
				}
				sb.WriteByte(c)
			}
			if !closed {
				return nil, parseError(start, "referencia [..] sin cerrar")
			}
			name := strings.TrimSpace(sb.String())
			if name == "" {
				return nil, parseError(start, "referencia [] vacía")
			}
			tokens = append(tokens, token{kind: tokBracketIdent, text: name, pos: start})
		default:
			if ch >= '0' && ch <= '9' || (ch == '.' && i+1 < n && src[i+1] >= '0' && src[i+1] <= '9') {
				numStart := i
				for i < n && src[i] >= '0' && src[i] <= '9' {
					advance()
				}
				if i < n && src[i] == '.' {
					advance()
					for i < n && src[i] >= '0' && src[i] <= '9' {
						advance()
					}
				}
				if i < n && (src[i] == 'e' || src[i] == 'E') {
					expPos := i
					advance()
					if i < n && (src[i] == '+' || src[i] == '-') {
						advance()
					}
					digits := 0
					for i < n && src[i] >= '0' && src[i] <= '9' {
						advance()
						digits++
					}
					if digits == 0 {
						return nil, parseError(Pos{Offset: expPos, Line: start.Line, Column: start.Column + (expPos - numStart)}, "exponente inválido")
					}
				}
				tokens = append(tokens, token{kind: tokNumber, text: src[numStart:i], pos: start})
			} else if isIdentStart(ch) {
				identStart := i
				advance()
				for i < n && isIdentPart(src[i]) {
					advance()
				}
				tokens = append(tokens, token{kind: tokIdent, text: src[identStart:i], pos: start})
			} else {
				return nil, parseError(start, "carácter inesperado %q", string(ch))
			}
		}
	}
	tokens = append(tokens, token{kind: tokEOF, pos: Pos{Offset: n, Line: line, Column: col}})
	return tokens, nil
}

func isIdentStart(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b >= 0x80
}

func isIdentPart(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}
