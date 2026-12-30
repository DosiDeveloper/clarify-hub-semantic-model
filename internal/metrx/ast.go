// Package metrx implementa el lexer, el parser y el AST del subconjunto
// de Metrx soportado por el motor semántico (fase 1).
package metrx

import "strings"

// Pos es una posición dentro del texto de la Metrx (1-based para línea/columna).
type Pos struct {
	Offset int `json:"offset"`
	Line   int `json:"line"`
	Column int `json:"column"`
}

// Expr es un nodo de expresión de Metrx.
type Expr interface {
	Position() Pos
	exprNode()
}

// Query es un documento de Metrx:
//
//	DEFINE MEASURE ... (opcional, repetible)
//	EVALUATE <expresión de tabla>
//	ORDER BY <expr> [DESC|ASC], ...
type Query struct {
	Define   []MeasureDef
	Evaluate Expr
	OrderBy  []OrderItem
}

// MeasureDef es una medida definida en la propia consulta (DEFINE MEASURE).
// Entity queda vacío si la medida no está calificada.
type MeasureDef struct {
	Entity string
	Name   string
	Expr   Expr
	Pos    Pos
}

// OrderItem es un elemento de ORDER BY.
type OrderItem struct {
	Expr Expr
	Desc bool
	Pos  Pos
}

// NumberLit es un literal numérico.
type NumberLit struct {
	Raw string
	Pos Pos
}

func (n *NumberLit) Position() Pos { return n.Pos }
func (*NumberLit) exprNode()       {}

// StringLit es un literal de texto con comillas dobles.
type StringLit struct {
	Value string
	Pos   Pos
}

func (s *StringLit) Position() Pos { return s.Pos }
func (*StringLit) exprNode()       {}

// BoolLit es TRUE o FALSE.
type BoolLit struct {
	Value bool
	Pos   Pos
}

func (b *BoolLit) Position() Pos { return b.Pos }
func (*BoolLit) exprNode()       {}

// NameExpr es un identificador sin corchetes (entidad o palabra clave como
// ASC/DESC en argumentos de funciones de tabla).
type NameExpr struct {
	Name string
	Pos  Pos
}

func (n *NameExpr) Position() Pos { return n.Pos }
func (*NameExpr) exprNode()       {}

// ColumnRef es entidad[columna].
type ColumnRef struct {
	Table  string
	Column string
	Pos    Pos
}

func (c *ColumnRef) Position() Pos { return c.Pos }
func (*ColumnRef) exprNode()       {}

// MeasureRef es [medida].
type MeasureRef struct {
	Name string
	Pos  Pos
}

func (m *MeasureRef) Position() Pos { return m.Pos }
func (*MeasureRef) exprNode()       {}

// UnaryExpr es -x, +x o NOT x.
type UnaryExpr struct {
	Op  string // "-", "+", "NOT"
	X   Expr
	Pos Pos
}

func (u *UnaryExpr) Position() Pos { return u.Pos }
func (*UnaryExpr) exprNode()       {}

// BinaryExpr es x op y.
type BinaryExpr struct {
	Op    string
	Left  Expr
	Right Expr
	Pos   Pos
}

func (b *BinaryExpr) Position() Pos { return b.Pos }
func (*BinaryExpr) exprNode()       {}

// CallExpr es una llamada a función.
type CallExpr struct {
	Name string
	Args []Expr
	Pos  Pos
}

func (c *CallExpr) Position() Pos { return c.Pos }
func (*CallExpr) exprNode()       {}

// InExpr es x IN {a, b, ...} o x NOT IN {...}.
type InExpr struct {
	X    Expr
	List []Expr
	Not  bool
	Pos  Pos
}

func (i *InExpr) Position() Pos { return i.Pos }
func (*InExpr) exprNode()       {}

// VarBinding es una variable local de VAR nombre = expr.
type VarBinding struct {
	Name string
	Expr Expr
	Pos  Pos
}

// VarExpr es VAR x = ... [VAR y = ...] RETURN expr.
type VarExpr struct {
	Bindings []VarBinding
	Body     Expr
	Pos      Pos
}

func (v *VarExpr) Position() Pos { return v.Pos }
func (*VarExpr) exprNode()       {}

// Walk recorre el AST en profundidad (preorden).
func Walk(e Expr, visit func(Expr)) {
	if e == nil {
		return
	}
	visit(e)
	switch n := e.(type) {
	case *UnaryExpr:
		Walk(n.X, visit)
	case *BinaryExpr:
		Walk(n.Left, visit)
		Walk(n.Right, visit)
	case *CallExpr:
		for _, a := range n.Args {
			Walk(a, visit)
		}
	case *InExpr:
		Walk(n.X, visit)
		for _, a := range n.List {
			Walk(a, visit)
		}
	case *VarExpr:
		for _, b := range n.Bindings {
			Walk(b.Expr, visit)
		}
		Walk(n.Body, visit)
	}
}

// MeasureRefs devuelve los nombres de medidas referenciadas en una expresión,
// sin duplicados y en orden de aparición.
func MeasureRefs(e Expr) []string {
	seen := map[string]bool{}
	var out []string
	Walk(e, func(n Expr) {
		m, ok := n.(*MeasureRef)
		if !ok {
			return
		}
		key := strings.ToLower(m.Name)
		if !seen[key] {
			seen[key] = true
			out = append(out, m.Name)
		}
	})
	return out
}

// ColumnRefs devuelve las referencias entidad[columna] de una expresión.
func ColumnRefs(e Expr) []*ColumnRef {
	var out []*ColumnRef
	Walk(e, func(n Expr) {
		if c, ok := n.(*ColumnRef); ok {
			out = append(out, c)
		}
	})
	return out
}
