package metrx

import "strings"

// ParseExpression parsea una expresión de Metrx aislada (p. ej. el campo `metrx:` de
// una métrica del modelo).
func ParseExpression(src string) (Expr, error) {
	p, err := newParser(src)
	if err != nil {
		return nil, err
	}
	expr, err := p.parseExpr(1)
	if err != nil {
		return nil, err
	}
	if tok := p.current(); tok.kind != tokEOF {
		return nil, parseError(tok.pos, "texto inesperado %q", tok.text)
	}
	return expr, nil
}

// ParseQuery parsea un documento DEFINE ... EVALUATE ... ORDER BY ...
func ParseQuery(src string) (*Query, error) {
	if strings.TrimSpace(src) == "" {
		return nil, parseError(Pos{Offset: 0, Line: 1, Column: 1}, "consulta de Metrx vacía")
	}
	p, err := newParser(src)
	if err != nil {
		return nil, err
	}
	q := &Query{}

	// DEFINE es opcional.
	if p.current().isWord("DEFINE") {
		p.next()
		for p.current().isWord("MEASURE") {
			def, err := p.parseMeasureDef()
			if err != nil {
				return nil, err
			}
			q.Define = append(q.Define, def)
		}
		if len(q.Define) == 0 {
			tok := p.current()
			return nil, parseError(tok.pos, "se esperaba MEASURE después de DEFINE")
		}
	}

	if !p.current().isWord("EVALUATE") {
		tok := p.current()
		if tok.kind == tokEOF {
			return nil, parseError(tok.pos, "falta EVALUATE")
		}
		return nil, parseError(tok.pos, "se esperaba EVALUATE y llegó %q", tok.text)
	}
	p.next()

	eval, err := p.parseExpr(1)
	if err != nil {
		return nil, err
	}
	q.Evaluate = eval

	if p.current().isWord("ORDER") {
		p.next()
		if !p.current().isWord("BY") {
			return nil, parseError(p.current().pos, "se esperaba BY después de ORDER")
		}
		p.next()
		for {
			expr, err := p.parseExpr(1)
			if err != nil {
				return nil, err
			}
			item := OrderItem{Expr: expr, Pos: expr.Position()}
			if p.current().isWord("DESC") {
				item.Desc = true
				p.next()
			} else if p.current().isWord("ASC") {
				p.next()
			}
			q.OrderBy = append(q.OrderBy, item)
			if p.current().kind == tokComma {
				p.next()
				continue
			}
			break
		}
	}

	if tok := p.current(); tok.kind != tokEOF {
		return nil, parseError(tok.pos, "texto inesperado %q", tok.text)
	}
	return q, nil
}

// ---------------------------------------------------------------------------
// Parser
// ---------------------------------------------------------------------------

type parser struct {
	tokens []token
	idx    int
}

func newParser(src string) (*parser, error) {
	toks, err := lex(src)
	if err != nil {
		return nil, err
	}
	return &parser{tokens: toks}, nil
}

func (p *parser) current() token {
	if p.idx >= len(p.tokens) {
		return p.tokens[len(p.tokens)-1]
	}
	return p.tokens[p.idx]
}

func (p *parser) peek(offset int) token {
	i := p.idx + offset
	if i < 0 {
		i = 0
	}
	if i >= len(p.tokens) {
		return p.tokens[len(p.tokens)-1]
	}
	return p.tokens[i]
}

func (p *parser) next() token {
	tok := p.current()
	if p.idx < len(p.tokens)-1 {
		p.idx++
	}
	return tok
}

func (p *parser) expect(kind tokenKind, what string) (token, error) {
	tok := p.current()
	if tok.kind != kind {
		if tok.kind == tokEOF {
			return tok, parseError(tok.pos, "se esperaba %s y llegó el final", what)
		}
		return tok, parseError(tok.pos, "se esperaba %s y llegó %q", what, tok.text)
	}
	p.next()
	return tok, nil
}

func (p *parser) expectWord(word string) (token, error) {
	tok := p.current()
	if !tok.isWord(word) {
		if tok.kind == tokEOF {
			return tok, parseError(tok.pos, "se esperaba %s y llegó el final", word)
		}
		return tok, parseError(tok.pos, "se esperaba %s y llegó %q", word, tok.text)
	}
	p.next()
	return tok, nil
}

func (p *parser) parseMeasureDef() (MeasureDef, error) {
	start, _ := p.expectWord("MEASURE")
	def := MeasureDef{Pos: start.pos}
	tok := p.current()
	switch tok.kind {
	case tokBracketIdent:
		def.Name = tok.text
		p.next()
	case tokIdent, tokQuotedIdent:
		first := tok.text
		p.next()
		if p.current().kind == tokBracketIdent {
			def.Entity = first
			def.Name = p.current().text
			p.next()
		} else {
			def.Name = first
		}
	default:
		return def, parseError(tok.pos, "nombre de medida inválido")
	}
	if strings.TrimSpace(def.Name) == "" {
		return def, parseError(start.pos, "la medida necesita un nombre")
	}
	if _, err := p.expect(tokEq, "'='"); err != nil {
		return def, err
	}
	expr, err := p.parseExpr(1)
	if err != nil {
		return def, err
	}
	def.Expr = expr
	return def, nil
}

// Precedencias (mayor número = más fuerte).
const (
	precOr     = 1
	precAnd    = 2
	precCmp    = 3
	precConcat = 4
	precAdd    = 5
	precMul    = 6
	precUnary  = 7
)

func (p *parser) parseExpr(minPrec int) (Expr, error) {
	// VAR ... RETURN ... es una expresión completa.
	if p.current().isWord("VAR") {
		return p.parseVarExpr(minPrec)
	}
	left, err := p.parsePrefix()
	if err != nil {
		return nil, err
	}
	for {
		tok := p.current()
		op := ""
		prec := 0
		consume := 1
		switch tok.kind {
		case tokOr:
			op, prec = "OR", precOr
		case tokAnd:
			op, prec = "AND", precAnd
		case tokAmp:
			op, prec = "&", precConcat
		case tokPlus:
			op, prec = "+", precAdd
		case tokMinus:
			op, prec = "-", precAdd
		case tokStar:
			op, prec = "*", precMul
		case tokSlash:
			op, prec = "/", precMul
		case tokEq:
			op, prec = "=", precCmp
		case tokNe:
			op, prec = "<>", precCmp
		case tokLt:
			op, prec = "<", precCmp
		case tokLe:
			op, prec = "<=", precCmp
		case tokGt:
			op, prec = ">", precCmp
		case tokGe:
			op, prec = ">=", precCmp
		case tokIdent:
			upper := strings.ToUpper(tok.text)
			switch upper {
			case "OR":
				op, prec = "OR", precOr
			case "AND":
				op, prec = "AND", precAnd
			case "IN":
				op, prec = "IN", precCmp
			case "NOT":
				if p.peek(1).isWord("IN") {
					op, prec = "NOT IN", precCmp
					consume = 2
				}
			}
		}
		if prec == 0 || prec < minPrec {
			break
		}
		p.next()
		if consume == 2 {
			p.next()
		}
		if op == "IN" || op == "NOT IN" {
			pos := tok.pos
			if _, err := p.expect(tokLBrace, "'{'"); err != nil {
				return nil, err
			}
			var list []Expr
			if p.current().kind == tokRBrace {
				return nil, parseError(p.current().pos, "la lista de IN no puede estar vacía")
			}
			for {
				item, err := p.parseExpr(1)
				if err != nil {
					return nil, err
				}
				list = append(list, item)
				if p.current().kind == tokComma {
					p.next()
					continue
				}
				break
			}
			if _, err := p.expect(tokRBrace, "'}'"); err != nil {
				return nil, err
			}
			left = &InExpr{X: left, List: list, Not: op == "NOT IN", Pos: pos}
			continue
		}
		right, err := p.parseExpr(prec + 1)
		if err != nil {
			return nil, err
		}
		left = &BinaryExpr{Op: op, Left: left, Right: right, Pos: tok.pos}
	}
	return left, nil
}

func (p *parser) parseVarExpr(minPrec int) (Expr, error) {
	start := p.current().pos
	var bindings []VarBinding
	for p.current().isWord("VAR") {
		p.next()
		nameTok := p.current()
		if nameTok.kind != tokIdent && nameTok.kind != tokQuotedIdent {
			return nil, parseError(nameTok.pos, "se esperaba un nombre de variable después de VAR")
		}
		p.next()
		if _, err := p.expect(tokEq, "'='"); err != nil {
			return nil, err
		}
		value, err := p.parseExpr(1)
		if err != nil {
			return nil, err
		}
		bindings = append(bindings, VarBinding{Name: nameTok.text, Expr: value, Pos: nameTok.pos})
	}
	if _, err := p.expectWord("RETURN"); err != nil {
		return nil, err
	}
	body, err := p.parseExpr(minPrec)
	if err != nil {
		return nil, err
	}
	return &VarExpr{Bindings: bindings, Body: body, Pos: start}, nil
}

func (p *parser) parsePrefix() (Expr, error) {
	tok := p.current()
	switch tok.kind {
	case tokNumber:
		p.next()
		return &NumberLit{Raw: tok.text, Pos: tok.pos}, nil
	case tokString:
		p.next()
		return &StringLit{Value: tok.text, Pos: tok.pos}, nil
	case tokBracketIdent:
		p.next()
		return &MeasureRef{Name: tok.text, Pos: tok.pos}, nil
	case tokLParen:
		p.next()
		expr, err := p.parseExpr(1)
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(tokRParen, "')'"); err != nil {
			return nil, err
		}
		return expr, nil
	case tokMinus, tokPlus:
		p.next()
		x, err := p.parseExpr(precUnary)
		if err != nil {
			return nil, err
		}
		op := "-"
		if tok.kind == tokPlus {
			op = "+"
		}
		return &UnaryExpr{Op: op, X: x, Pos: tok.pos}, nil
	case tokIdent, tokQuotedIdent:
		// NOT lógico (no confundir con NOT IN, que se maneja como infijo).
		if tok.isWord("NOT") {
			p.next()
			x, err := p.parseExpr(precCmp)
			if err != nil {
				return nil, err
			}
			return &UnaryExpr{Op: "NOT", X: x, Pos: tok.pos}, nil
		}
		if tok.kind == tokIdent && tok.isWord("TRUE") {
			p.next()
			return &BoolLit{Value: true, Pos: tok.pos}, nil
		}
		if tok.kind == tokIdent && tok.isWord("FALSE") {
			p.next()
			return &BoolLit{Value: false, Pos: tok.pos}, nil
		}
		p.next()
		// entidad[columna]
		if p.current().kind == tokBracketIdent {
			col := p.next()
			if tok.kind == tokQuotedIdent {
				return &ColumnRef{Table: tok.text, Column: col.text, Pos: tok.pos}, nil
			}
			return &ColumnRef{Table: tok.text, Column: col.text, Pos: tok.pos}, nil
		}
		// llamada a función
		if p.current().kind == tokLParen {
			p.next()
			call := &CallExpr{Name: tok.text, Pos: tok.pos}
			if p.current().kind != tokRParen {
				for {
					arg, err := p.parseExpr(1)
					if err != nil {
						return nil, err
					}
					call.Args = append(call.Args, arg)
					if p.current().kind == tokComma {
						p.next()
						continue
					}
					break
				}
			}
			if _, err := p.expect(tokRParen, "')'"); err != nil {
				return nil, err
			}
			return call, nil
		}
		return &NameExpr{Name: tok.text, Pos: tok.pos}, nil
	case tokEOF:
		return nil, parseError(tok.pos, "expresión incompleta")
	default:
		return nil, parseError(tok.pos, "token inesperado %q", tok.text)
	}
}
