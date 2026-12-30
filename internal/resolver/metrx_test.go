package resolver

import (
	"strings"
	"testing"

	"github.com/dosideveloper/semantic-engine/internal/dialect"
	"github.com/dosideveloper/semantic-engine/internal/errs"
	"github.com/dosideveloper/semantic-engine/internal/metrx"
	"github.com/dosideveloper/semantic-engine/internal/query"
)

func resolveMetrxPlan(t *testing.T, r *Resolver, d dialect.Dialect, text string) (*Plan, error) {
	t.Helper()
	q, err := metrx.ParseQuery(text)
	if err != nil {
		return nil, err
	}
	return r.ResolveMetrx(q, nil, d)
}

func TestResolveMetrxSummarizeColumnsSQL(t *testing.T) {
	r := fixture(t)
	d := sqliteDialect(t)
	text := `EVALUATE SUMMARIZECOLUMNS(producto[categoria], "Gasto", [gasto_total], "Ticket", [ticket_promedio]) ORDER BY [Gasto] DESC`
	plan, err := resolveMetrxPlan(t, r, d, text)
	if err != nil {
		t.Fatalf("ResolveMetrx: %v", err)
	}
	wantParts := []string{
		`SELECT "producto"."categoria" AS "categoria", (SUM("compra"."total")) AS "Gasto", (SUM("compra"."total") / COUNT(DISTINCT "compra"."id")) AS "Ticket"`,
		`FROM "compras" AS "compra"`,
		`JOIN "productos" AS "producto" ON "compra"."producto_id" = "producto"."id"`,
		`GROUP BY "producto"."categoria"`,
		`ORDER BY "Gasto" DESC`,
	}
	for _, part := range wantParts {
		if !strings.Contains(plan.SQL, part) {
			t.Errorf("SQL no contiene %q:\n%s", part, plan.SQL)
		}
	}
	if got := strings.Join(plan.Columns, ","); got != "categoria,Gasto,Ticket" {
		t.Errorf("columns = %s", got)
	}
	if len(plan.Args) != 0 {
		t.Errorf("args = %#v", plan.Args)
	}
	if got := strings.Join(plan.Entities, ","); got != "compra,producto" {
		t.Errorf("entities = %s", got)
	}
	if plan.Connection != "local" {
		t.Errorf("connection = %s", plan.Connection)
	}
}

func TestResolveMetrxParameterizedFilterByDialect(t *testing.T) {
	r := fixture(t)
	for _, tc := range []struct {
		dialectName string
		placeholder string
		quote       string
	}{
		{"sqlite", "?", `"`},
		{"postgres", "$1", `"`},
		{"mysql", "?", "`"},
	} {
		t.Run(tc.dialectName, func(t *testing.T) {
			d, err := dialect.For(tc.dialectName)
			if err != nil {
				t.Fatal(err)
			}
			text := `EVALUATE FILTER(compra, producto[nombre] = "Pan" AND compra[id] IN {1, 2})`
			plan, err := resolveMetrxPlan(t, r, d, text)
			if err != nil {
				t.Fatalf("ResolveMetrx: %v", err)
			}
			wantExpr := tc.quote + "producto" + tc.quote + "." + tc.quote + "nombre" + tc.quote + " = " + tc.placeholder
			if !strings.Contains(plan.SQL, wantExpr) {
				t.Errorf("%s no encontrado:\n%s", wantExpr, plan.SQL)
			}
			if strings.Contains(plan.SQL, `"Pan"`) || strings.Contains(plan.SQL, `'Pan'`) {
				t.Errorf("el literal no debe ir incrustado en SQL:\n%s", plan.SQL)
			}
			if len(plan.Args) != 1 || plan.Args[0] != "Pan" {
				t.Errorf("args = %#v", plan.Args)
			}
			if !strings.Contains(plan.SQL, `SELECT DISTINCT`) || !strings.Contains(plan.SQL, `JOIN`) ||
				!strings.Contains(plan.SQL, `producto`) || !strings.Contains(plan.SQL, `AS `+tc.quote+"producto"+tc.quote) {
				t.Errorf("SQL inesperado:\n%s", plan.SQL)
			}
			if got := strings.Join(plan.Columns, ","); got != "id,fecha,producto_id,cantidad,total" {
				t.Errorf("columns = %s", got)
			}
		})
	}
}

func TestResolveMetrxDivideDefineMeasureAndStrings(t *testing.T) {
	r := fixture(t)
	d := sqliteDialect(t)
	text := `DEFINE MEASURE margen = DIVIDE([gasto_total], [unidades_total], 0)
EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Margen", [margen], "Etiqueta", "Pan " & producto[nombre])`
	plan, err := resolveMetrxPlan(t, r, d, text)
	if err != nil {
		t.Fatalf("ResolveMetrx: %v", err)
	}
	for _, part := range []string{
		`CASE WHEN`,
		`THEN 0 ELSE`,
		`CAST(`,
		`/ ((SUM("compra"."cantidad")))`,
		`AS "Margen"`,
		`||`,
		`AS "Etiqueta"`,
		`GROUP BY "producto"."nombre"`,
	} {
		if !strings.Contains(plan.SQL, part) {
			t.Errorf("SQL no contiene %q:\n%s", part, plan.SQL)
		}
	}
	if len(plan.Args) != 1 || plan.Args[0] != "Pan " {
		t.Errorf("args = %#v", plan.Args)
	}
}

func TestResolveMetrxCalculateOnSQLMetrics(t *testing.T) {
	r := fixture(t)
	d := sqliteDialect(t)
	text := `EVALUATE SUMMARIZECOLUMNS(producto[categoria], "GastoPan", CALCULATE([gasto_total], producto[nombre] = "Pan"), "TicketPan", CALCULATE([ticket_promedio], producto[nombre] = "Pan"))`
	plan, err := resolveMetrxPlan(t, r, d, text)
	if err != nil {
		t.Fatalf("ResolveMetrx: %v", err)
	}
	for _, part := range []string{
		`CASE WHEN`,
		`"producto"."nombre" = ?`,
		`THEN ("compra"."total")`,
		`COUNT(DISTINCT CASE WHEN`,
		`THEN ("compra"."id")`,
		`AS "GastoPan"`,
		`AS "TicketPan"`,
		`GROUP BY "producto"."categoria"`,
	} {
		if !strings.Contains(plan.SQL, part) {
			t.Errorf("SQL no contiene %q:\n%s", part, plan.SQL)
		}
	}
	// El filtro de TicketPan aparece en dos agregados (SUM y COUNT DISTINCT),
	// por lo que su parámetro se repite una vez por aparición en el SQL.
	if len(plan.Args) != 3 {
		t.Errorf("args = %#v", plan.Args)
	}
	for i, arg := range plan.Args {
		if arg != "Pan" {
			t.Errorf("args[%d] = %#v", i, arg)
		}
	}
}

func TestResolveMetrxCalculateAllAndSummarize(t *testing.T) {
	r := fixture(t)
	d := sqliteDialect(t)
	text := `EVALUATE SUMMARIZE(FILTER(compra, compra[total] >= 50), producto[categoria], "Total", CALCULATE([gasto_total], ALL(compra)))`
	plan, err := resolveMetrxPlan(t, r, d, text)
	if err != nil {
		t.Fatalf("ResolveMetrx: %v", err)
	}
	if !strings.Contains(plan.SQL, `(SELECT (SUM("compra"."total"))`) {
		t.Errorf("falta subconsulta escalar de ALL:\n%s", plan.SQL)
	}
	// El filtro de la consulta (total >= 50) sigue aplicándose a la tabla externa.
	idxSub := strings.Index(plan.SQL, `(SELECT`)
	idxWhere := strings.Index(plan.SQL, `WHERE`)
	if idxWhere < idxSub {
		t.Errorf("el WHERE externo debería ir después de la subconsulta:\n%s", plan.SQL)
	}
	if !strings.Contains(plan.SQL[idxWhere:], `"compra"."total" >= 50`) {
		t.Errorf("falta filtro externo:\n%s", plan.SQL)
	}
	if got := strings.Join(plan.Columns, ","); got != "categoria,Total" {
		t.Errorf("columns = %s", got)
	}
}

func TestResolveMetrxTopNAndFanout(t *testing.T) {
	r := fixture(t)
	d := sqliteDialect(t)
	plan, err := resolveMetrxPlan(t, r, d,
		`EVALUATE TOPN(3, SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total]), [Gasto], DESC)`)
	if err != nil {
		t.Fatalf("ResolveMetrx TOPN: %v", err)
	}
	if !strings.Contains(plan.SQL, `ORDER BY "Gasto" DESC`) || !strings.Contains(plan.SQL, `LIMIT 3`) {
		t.Errorf("TOPN SQL inesperado:\n%s", plan.SQL)
	}

	plan, err = resolveMetrxPlan(t, r, d,
		`EVALUATE TOPN(2, SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total]), [Gasto], ASC)`)
	if err != nil {
		t.Fatalf("ResolveMetrx TOPN ASC: %v", err)
	}
	if !strings.Contains(plan.SQL, `ORDER BY "Gasto" ASC`) {
		t.Errorf("TOPN ASC SQL inesperado:\n%s", plan.SQL)
	}

	// Join con fan-out: COUNT(*) de la métrica SQL debe convertirse en
	// COUNT(DISTINCT pk) al expandirse desde una dimensión de ingrediente.
	plan, err = resolveMetrxPlan(t, r, d,
		`EVALUATE SUMMARIZECOLUMNS(ingrediente[nombre], "Recetas", [num_recetas])`)
	if err != nil {
		t.Fatalf("ResolveMetrx fanout: %v", err)
	}
	for _, part := range []string{
		`COUNT(DISTINCT "receta"."id")`,
		`JOIN "receta_ingredientes" AS "receta_ingrediente"`,
		`JOIN "ingredientes" AS "ingrediente"`,
		`GROUP BY "ingrediente"."nombre"`,
	} {
		if !strings.Contains(plan.SQL, part) {
			t.Errorf("SQL no contiene %q:\n%s", part, plan.SQL)
		}
	}
	if !plan.Fanout {
		t.Error("plan.Fanout debería ser true")
	}
}

func TestResolveMetrxValidationErrors(t *testing.T) {
	r := fixture(t)
	d := sqliteDialect(t)
	cases := []struct {
		name string
		text string
		code string
	}{
		{
			name: "entidad desconocida",
			text: `EVALUATE FILTER(nope, nope[id] = 1)`,
			code: errs.CodeEntityNotFound,
		},
		{
			name: "campo desconocido",
			text: `EVALUATE SUMMARIZECOLUMNS(producto[nope], "X", [gasto_total])`,
			code: errs.CodeFieldNotFound,
		},
		{
			name: "medida desconocida",
			text: `EVALUATE SUMMARIZECOLUMNS(producto[nombre], "X", [nope])`,
			code: errs.CodeMetricNotFound,
		},
		{
			name: "entidades sin camino",
			text: `EVALUATE SUMMARIZECOLUMNS(producto[nombre], receta[nombre], "X", [gasto_total])`,
			code: errs.CodeJoinImpossible,
		},
		{
			name: "función no soportada",
			text: `EVALUATE SUMMARIZECOLUMNS(producto[nombre], "X", MEDIAN(compra[total]))`,
			code: errs.CodeInvalidQuery,
		},
		{
			name: "filtro CALCULATE con agregado",
			text: `EVALUATE SUMMARIZECOLUMNS(producto[nombre], "X", CALCULATE([gasto_total], SUM(compra[total]) > 10))`,
			code: errs.CodeInvalidQuery,
		},
		{
			name: "DEFINE duplicada",
			text: `DEFINE MEASURE a = 1 MEASURE a = 2 EVALUATE SUMMARIZECOLUMNS(producto[nombre], "X", [a])`,
			code: errs.CodeInvalidQuery,
		},
		{
			name: "DEFINE circular",
			text: `DEFINE MEASURE a = [b] MEASURE b = [a] EVALUATE SUMMARIZECOLUMNS(producto[nombre], "X", [a])`,
			code: errs.CodeInvalidQuery,
		},
		{
			name: "expresión de tabla no soportada",
			text: `EVALUATE CALCULATETABLE(compra)`,
			code: errs.CodeInvalidQuery,
		},
		{
			name: "TOPN sin entero",
			text: `EVALUATE TOPN("3", SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total]), [Gasto])`,
			code: errs.CodeInvalidQuery,
		},
		{
			name: "columna duplicada",
			text: `EVALUATE SUMMARIZECOLUMNS(producto[nombre], "nombre", [gasto_total])`,
			code: errs.CodeInvalidQuery,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := resolveMetrxPlan(t, r, d, tc.text)
			assertCode(t, err, tc.code)
		})
	}

	// Una métrica de Metrx no puede usarse desde query.Resolve (SQL).
	_, err := r.Resolve(query.Query{Entity: "compra", Metrics: []string{"gasto_metrx"}}, d)
	assertCode(t, err, errs.CodeInvalidQuery)
}

func TestResolveMetrxGeneratedSQLUnterminated(t *testing.T) {
	// El SQL de la Metrx no debe contener marcadores internos sin convertir.
	r := fixture(t)
	d := sqliteDialect(t)
	plan, err := resolveMetrxPlan(t, r, d,
		`EVALUATE FILTER(compra, producto[nombre] = "Pan")`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(plan.SQL, '\x00') {
		t.Errorf("SQL conserva marcadores internos: %q", plan.SQL)
	}
}
