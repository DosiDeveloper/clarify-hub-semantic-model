package metrx

import (
	"errors"
	"strings"
	"testing"

	"github.com/dosideveloper/semantic-engine/internal/errs"
)

func TestParseQueryFull(t *testing.T) {
	src := `
// consulta de ejemplo
-- comentario de línea SQL
/* bloque
   multilínea */
DEFINE
  MEASURE margen = DIVIDE([gasto_total], [unidades_total])
  MEASURE compra[ticket_2] = [gasto_total] / 2
EVALUATE SUMMARIZECOLUMNS(
  producto[nombre],
  'producto'[categoria],
  "Margen", [margen],
  "Ticket", [ticket_2]
)
ORDER BY [Margen] DESC, producto[nombre]
`
	q, err := ParseQuery(src)
	if err != nil {
		t.Fatalf("ParseQuery: %v", err)
	}
	if len(q.Define) != 2 {
		t.Fatalf("DEFINE = %d", len(q.Define))
	}
	if q.Define[0].Name != "margen" || q.Define[0].Entity != "" {
		t.Errorf("define[0] = %+v", q.Define[0])
	}
	if q.Define[1].Name != "ticket_2" || q.Define[1].Entity != "compra" {
		t.Errorf("define[1] = %+v", q.Define[1])
	}
	call, ok := q.Evaluate.(*CallExpr)
	if !ok || !strings.EqualFold(call.Name, "SUMMARIZECOLUMNS") {
		t.Fatalf("EVALUATE = %#v", q.Evaluate)
	}
	if len(call.Args) != 6 {
		t.Fatalf("args = %d", len(call.Args))
	}
	first, ok := call.Args[0].(*ColumnRef)
	if !ok || first.Table != "producto" || first.Column != "nombre" {
		t.Errorf("arg0 = %#v", call.Args[0])
	}
	if lit, ok := call.Args[2].(*StringLit); !ok || lit.Value != "Margen" {
		t.Errorf("arg2 = %#v", call.Args[2])
	}
	if m, ok := call.Args[3].(*MeasureRef); !ok || m.Name != "margen" {
		t.Errorf("arg3 = %#v", call.Args[3])
	}
	if len(q.OrderBy) != 2 || !q.OrderBy[0].Desc || q.OrderBy[1].Desc {
		t.Errorf("ORDER BY = %+v", q.OrderBy)
	}
	if got := MeasureRefs(call); len(got) != 2 || got[0] != "margen" || got[1] != "ticket_2" {
		t.Errorf("MeasureRefs = %v", got)
	}
	if got := ColumnRefs(call); len(got) != 2 {
		t.Errorf("ColumnRefs = %v", got)
	}
}

func TestParsePrecedenceAndOperators(t *testing.T) {
	expr, err := ParseExpression("1 + 2 * 3 - 4 / 2")
	if err != nil {
		t.Fatalf("ParseExpression: %v", err)
	}
	add, ok := expr.(*BinaryExpr)
	if !ok || add.Op != "-" {
		t.Fatalf("raíz = %#v", expr)
	}
	plus, ok := add.Left.(*BinaryExpr)
	if !ok || plus.Op != "+" {
		t.Fatalf("izquierda = %#v", add.Left)
	}
	mul, ok := plus.Right.(*BinaryExpr)
	if !ok || mul.Op != "*" {
		t.Fatalf("producto = %#v", plus.Right)
	}

	notExpr, err := ParseExpression("NOT compra[total] > 10 AND compra[cantidad] <> 0 OR TRUE")
	if err != nil {
		t.Fatal(err)
	}
	or, ok := notExpr.(*BinaryExpr)
	if !ok || or.Op != "OR" {
		t.Fatalf("raíz OR = %#v", notExpr)
	}
	and, ok := or.Left.(*BinaryExpr)
	if !ok || and.Op != "AND" {
		t.Fatalf("izquierda AND = %#v", or.Left)
	}
	if _, ok := and.Right.(*BinaryExpr); !ok {
		t.Fatalf("derecha de AND = %#v", and.Right)
	}
}

func TestParseInVarAndLiterals(t *testing.T) {
	expr, err := ParseExpression(`VAR limite = 2 * 3
VAR lista = [total]
RETURN IF([total] IN {1, 2, 3} || NOT [total] NOT IN {4}, ROUND(ABS(-1.5), 2), BLANK())`)
	if err != nil {
		t.Fatalf("ParseExpression: %v", err)
	}
	v, ok := expr.(*VarExpr)
	if !ok || len(v.Bindings) != 2 {
		t.Fatalf("VAR = %#v", expr)
	}
	if v.Bindings[0].Name != "limite" || v.Bindings[1].Name != "lista" {
		t.Errorf("bindings = %+v", v.Bindings)
	}
	call, ok := v.Body.(*CallExpr)
	if !ok || !strings.EqualFold(call.Name, "IF") {
		t.Fatalf("cuerpo = %#v", v.Body)
	}
	or, ok := call.Args[0].(*BinaryExpr)
	if !ok || or.Op != "OR" {
		t.Fatalf("condición = %#v", call.Args[0])
	}
	in, ok := or.Left.(*InExpr)
	if !ok || in.Not || len(in.List) != 3 {
		t.Fatalf("IN = %#v", or.Left)
	}
	notIn, ok := or.Right.(*UnaryExpr)
	if !ok || notIn.Op != "NOT" {
		t.Fatalf("NOT IN = %#v", or.Right)
	}
	inner, ok := notIn.X.(*InExpr)
	if !ok || !inner.Not {
		t.Errorf("NOT IN interno = %#v", notIn.X)
	}

	str, err := ParseExpression(`"hola ""mundo"""`)
	if err != nil {
		t.Fatal(err)
	}
	lit, ok := str.(*StringLit)
	if !ok || lit.Value != `hola "mundo"` {
		t.Errorf("string = %#v", str)
	}
	quoted, err := ParseExpression(`'mi entidad'[campo]`)
	if err != nil {
		t.Fatal(err)
	}
	col, ok := quoted.(*ColumnRef)
	if !ok || col.Table != "mi entidad" || col.Column != "campo" {
		t.Errorf("quoted = %#v", quoted)
	}
}

func TestParseErrorsWithPosition(t *testing.T) {
	cases := []struct {
		name    string
		src     string
		line    int
		column  int
		message string
	}{
		{name: "vacía", src: "  \n ", line: 1, column: 1, message: "vacía"},
		{name: "sin evaluate", src: "SUMMARIZECOLUMNS(a[b])", line: 1, column: 1, message: "EVALUATE"},
		{name: "texto tras consulta", src: "EVALUATE compra extra", line: 1, column: 17, message: "inesperado"},
		{name: "literal sin cerrar", src: "EVALUATE FILTER(compra, compra[nombre] = \"Pan)", line: 1, column: 42, message: "sin cerrar"},
		{name: "corchete sin cerrar", src: "EVALUATE [total", line: 1, column: 10, message: "[..] sin cerrar"},
		{name: "carácter inválido", src: "EVALUATE compra\n  ?", line: 2, column: 3, message: "carácter inesperado"},
		{name: "comentario sin cerrar", src: "EVALUATE compra /* x", line: 1, column: 17, message: "/* sin cerrar"},
		{name: "IN vacío", src: "EVALUATE FILTER(compra, compra[id] IN {})", line: 1, column: 40, message: "vacía"},
		{name: "falta RETURN", src: "VAR x = 1", line: 1, column: 10, message: "RETURN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.name == "falta RETURN" {
				_, err = ParseExpression(tc.src)
			} else {
				_, err = ParseQuery(tc.src)
			}
			if err == nil {
				t.Fatalf("esperaba error de parseo")
			}
			var e *errs.Error
			if !errors.As(err, &e) {
				t.Fatalf("error no tipado: %v", err)
			}
			if e.Code != errs.CodeParseError {
				t.Fatalf("código = %s", e.Code)
			}
			details, ok := e.Details.(map[string]any)
			if !ok {
				t.Fatalf("detalles = %#v", e.Details)
			}
			if details["line"] != tc.line || details["column"] != tc.column {
				t.Errorf("posición = %v:%v, esperaba %d:%d (%s)", details["line"], details["column"], tc.line, tc.column, e.Message)
			}
			if !strings.Contains(e.Message, tc.message) {
				t.Errorf("mensaje = %q, esperaba contener %q", e.Message, tc.message)
			}
		})
	}
}
