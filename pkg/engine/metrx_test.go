package engine_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/dosideveloper/semantic-engine/internal/errs"
	"github.com/dosideveloper/semantic-engine/pkg/engine"
)

func metrxRowByKey(t *testing.T, res *engine.Result, keyCol int) map[string][]any {
	t.Helper()
	out := map[string][]any{}
	for _, row := range res.Rows {
		if keyCol >= len(row) {
			t.Fatalf("fila inesperada: %#v", row)
		}
		out[strings.TrimSpace(strings.ReplaceAll(toString(row[keyCol]), "\r", ""))] = row
	}
	return out
}

func toString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func metrxValue(t *testing.T, res *engine.Result, row []any, column string) any {
	t.Helper()
	for i, c := range res.Columns {
		if c == column {
			return row[i]
		}
	}
	t.Fatalf("columna %q no encontrada en %v", column, res.Columns)
	return nil
}

func TestQueryMetrxSummarizeColumnsAndCache(t *testing.T) {
	env := newTestEnv(t, 0)
	ctx := context.Background()

	text := `EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total])
ORDER BY [Gasto] DESC`
	res, err := env.eng.QueryMetrx(ctx, text)
	if err != nil {
		t.Fatalf("QueryMetrx: %v", err)
	}
	if res.Cached {
		t.Error("la primera consulta de Metrx no debe venir de caché")
	}
	if res.Language != "metrx" {
		t.Errorf("language = %q", res.Language)
	}
	if res.SQL == "" {
		t.Error("SQL generado vacío")
	}
	if got := strings.Join(res.Columns, ","); got != "nombre,Gasto" {
		t.Fatalf("columns = %s", got)
	}
	if len(res.Rows) != 5 {
		t.Fatalf("filas = %d: %#v", len(res.Rows), res.Rows)
	}
	if res.Rows[0][0] != "Pan" {
		t.Errorf("primera fila = %#v", res.Rows[0])
	}
	approx(t, res.Rows[0][1], 170.5)

	// Misma consulta con espacios/saltos distintos -> caché.
	res2, err := env.eng.QueryMetrx(ctx, "  \r\n"+text+"\n  ")
	if err != nil {
		t.Fatalf("QueryMetrx cached: %v", err)
	}
	if !res2.Cached {
		t.Error("la segunda consulta de Metrx debería venir de caché")
	}

	// Lo mismo con --sql / PreviewMetrx no ejecuta ni escribe en caché.
	preview, err := env.eng.PreviewMetrx(ctx, `EVALUATE FILTER(compra, producto[nombre] = "Pan")`)
	if err != nil {
		t.Fatalf("PreviewMetrx: %v", err)
	}
	if preview.Language != "metrx" || !strings.Contains(preview.SQL, "?") {
		t.Errorf("preview = %+v", preview)
	}
	if len(preview.Args) != 1 || preview.Args[0] != "Pan" {
		t.Errorf("preview args = %#v", preview.Args)
	}
}

func TestQueryMetrxExampleMetricsAndCalculate(t *testing.T) {
	env := newTestEnv(t, 0)
	ctx := context.Background()

	res, err := env.eng.QueryMetrx(ctx, `EVALUATE SUMMARIZECOLUMNS(
  producto[categoria],
  "Ticket", [ticket_metrx],
  "GastoPan", [gasto_pan_metrx]
) ORDER BY producto[categoria]`)
	if err != nil {
		t.Fatalf("QueryMetrx métricas de Metrx: %v", err)
	}
	if len(res.Rows) != 5 {
		t.Fatalf("filas = %d: %#v", len(res.Rows), res.Rows)
	}
	rows := metrxRowByKey(t, res, 0)
	panaderia := rows["Panadería"]
	if panaderia == nil {
		t.Fatalf("falta categoría Panadería: %#v", res.Rows)
	}
	approx(t, metrxValue(t, res, panaderia, "GastoPan"), 170.5)
	approx(t, metrxValue(t, res, panaderia, "Ticket"), 42.625)
	if got := metrxValue(t, res, rows["Bebidas"], "GastoPan"); got != nil {
		t.Errorf("GastoPan en Bebidas = %#v, esperaba NULL", got)
	}
	approx(t, metrxValue(t, res, rows["Bebidas"], "Ticket"), 80)

	// CALCULATE sobre métrica SQL con filtro aditivo.
	res, err = env.eng.QueryMetrx(ctx, `EVALUATE SUMMARIZECOLUMNS(
  producto[categoria],
  "GastoPan", CALCULATE([gasto_total], producto[nombre] = "Pan")
)`)
	if err != nil {
		t.Fatalf("QueryMetrx CALCULATE SQL: %v", err)
	}
	rows = metrxRowByKey(t, res, 0)
	approx(t, metrxValue(t, res, rows["Panadería"], "GastoPan"), 170.5)
	for _, cat := range []string{"Bebidas", "Despensa", "Granos", "Lácteos"} {
		if got := metrxValue(t, res, rows[cat], "GastoPan"); got != nil {
			t.Errorf("GastoPan(%s) = %#v, esperaba NULL", cat, got)
		}
	}
}

func TestQueryMetrxFunctionsAndVariables(t *testing.T) {
	env := newTestEnv(t, 0)
	ctx := context.Background()

	text := `DEFINE MEASURE margen = DIVIDE([gasto_total], [unidades_total], 0)
EVALUATE SUMMARIZECOLUMNS(
  "Total", [gasto_total],
  "Margen", [margen],
  "Filas", COUNTROWS(compra),
  "Productos", DISTINCTCOUNT(producto[nombre]),
  "ConValor", COUNT(compra[total]),
  "MaxTotal", MAX(compra[total]),
  "MinTotal", MIN(compra[total]),
  "Promedio", AVERAGE(compra[total]),
  "UnidadesX", SUMX(compra, compra[cantidad]),
  "PromedioX", AVERAGEX(compra, compra[cantidad]),
  "MinX", MINX(compra, compra[total]),
  "Var", VAR x = 10 RETURN IF(x > 5, "grande", "pequeño"),
  "Switch", SWITCH(1, 1, "uno", 2, "dos", "otro"),
  "In", IF("Pan" IN {"Pan", "Leche"}, 1, 0),
  "Rounded", ROUND(ABS(-12.345), 2),
  "Vacio", ISBLANK(BLANK()),
  "Error", IFERROR(DIVIDE(10, 0), 99),
  "Texto", CONCATENATE("A", "B"),
  "Coalesce", COALESCE(BLANK(), 7)
)`
	res, err := env.eng.QueryMetrx(ctx, text)
	if err != nil {
		t.Fatalf("QueryMetrx funciones: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("filas = %d: %#v", len(res.Rows), res.Rows)
	}
	row := res.Rows[0]
	approx(t, metrxValue(t, res, row, "Total"), 472.5)
	approx(t, metrxValue(t, res, row, "Margen"), 472.5/198.2)
	approx(t, metrxValue(t, res, row, "Filas"), 10)
	approx(t, metrxValue(t, res, row, "Productos"), 5)
	approx(t, metrxValue(t, res, row, "ConValor"), 10)
	approx(t, metrxValue(t, res, row, "MaxTotal"), 80)
	approx(t, metrxValue(t, res, row, "MinTotal"), 18)
	approx(t, metrxValue(t, res, row, "Promedio"), 47.25)
	approx(t, metrxValue(t, res, row, "UnidadesX"), 198.2)
	approx(t, metrxValue(t, res, row, "PromedioX"), 19.82)
	approx(t, metrxValue(t, res, row, "MinX"), 18)
	if got := metrxValue(t, res, row, "Var"); got != "grande" {
		t.Errorf("Var = %#v", got)
	}
	if got := metrxValue(t, res, row, "Switch"); got != "uno" {
		t.Errorf("Switch = %#v", got)
	}
	approx(t, metrxValue(t, res, row, "In"), 1)
	approx(t, metrxValue(t, res, row, "Rounded"), 12.35)
	if got := metrxValue(t, res, row, "Vacio"); !truthy(got) {
		t.Errorf("Vacio = %#v", got)
	}
	approx(t, metrxValue(t, res, row, "Error"), 99)
	if got := metrxValue(t, res, row, "Texto"); got != "AB" {
		t.Errorf("Texto = %#v", got)
	}
	approx(t, metrxValue(t, res, row, "Coalesce"), 7)
}

func TestQueryMetrxFilterTopNDetailAndAll(t *testing.T) {
	env := newTestEnv(t, 0)
	ctx := context.Background()

	// TOPN
	res, err := env.eng.QueryMetrx(ctx, `EVALUATE TOPN(3, SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total]), [Gasto], DESC)`)
	if err != nil {
		t.Fatalf("TOPN: %v", err)
	}
	if len(res.Rows) != 3 {
		t.Fatalf("TOPN filas = %d: %#v", len(res.Rows), res.Rows)
	}
	approx(t, res.Rows[0][1], 170.5)
	approx(t, res.Rows[1][1], 107)
	approx(t, res.Rows[2][1], 80)

	// Tabla de detalle filtrada.
	res, err = env.eng.QueryMetrx(ctx, `EVALUATE FILTER(compra, compra[total] >= 60)`)
	if err != nil {
		t.Fatalf("FILTER detalle: %v", err)
	}
	if len(res.Rows) != 3 {
		t.Fatalf("FILTER filas = %d: %#v", len(res.Rows), res.Rows)
	}
	if got := strings.Join(res.Columns, ","); got != "id,fecha,producto_id,cantidad,total" {
		t.Errorf("columns = %s", got)
	}

	// ALL(compra) ignora el filtro de la consulta dentro de CALCULATE.
	res, err = env.eng.QueryMetrx(ctx, `EVALUATE SUMMARIZE(
  FILTER(compra, compra[total] >= 50),
  producto[categoria],
  "Total", CALCULATE([gasto_total], ALL(compra)),
  "Filtrado", [gasto_total]
) ORDER BY producto[categoria]`)
	if err != nil {
		t.Fatalf("ALL: %v", err)
	}
	if len(res.Rows) != 5 {
		t.Fatalf("ALL filas = %d: %#v", len(res.Rows), res.Rows)
	}
	rows := metrxRowByKey(t, res, 0)
	for _, row := range rows {
		approx(t, metrxValue(t, res, row, "Total"), 472.5)
	}
	approx(t, metrxValue(t, res, rows["Panadería"], "Filtrado"), 120.5)
	approx(t, metrxValue(t, res, rows["Lácteos"], "Filtrado"), 54)

	// El texto del filtro va parametrizado (intento de inyección seguro).
	inj := `EVALUATE FILTER(compra, producto[nombre] = "Pan' OR 1=1 --")`
	res, err = env.eng.QueryMetrx(ctx, inj)
	if err != nil {
		t.Fatalf("FILTER inyección: %v", err)
	}
	if len(res.Rows) != 0 {
		t.Errorf("la inyección devolvió filas: %#v", res.Rows)
	}
	if strings.Contains(res.SQL, "OR 1=1") {
		t.Errorf("el literal se incrustó en el SQL:\n%s", res.SQL)
	}
	if !strings.Contains(res.SQL, "?") {
		t.Errorf("se esperaba placeholder en el SQL:\n%s", res.SQL)
	}
}

func TestQueryMetrxErrorsReloadAndSQLCoexistence(t *testing.T) {
	env := newTestEnv(t, 0)
	ctx := context.Background()

	// Error de sintaxis con línea/columna.
	_, err := env.eng.QueryMetrx(ctx, "EVALUATE FILTER(\n  compra,\n  compra[total] >\n)")
	if err == nil {
		t.Fatal("esperaba error de parseo")
	}
	var typed *errs.Error
	if !errors.As(err, &typed) || typed.Code != errs.CodeParseError {
		t.Fatalf("error = %v", err)
	}
	details, ok := typed.Details.(map[string]any)
	if !ok || details["line"] != 4 || details["column"] != 1 {
		t.Errorf("detalles de parseo = %#v", typed.Details)
	}

	// Una métrica de Metrx no se puede pedir por el camino SQL.
	_, err = env.eng.Query(ctx, engine.Query{Entity: "compra", Metrics: []string{"ticket_metrx"}})
	assertErrCode(t, err, errs.CodeInvalidQuery)

	// Las métricas SQL siguen funcionando igual.
	res, err := env.eng.Query(ctx, engine.Query{
		Entity:  "compra",
		Metrics: []string{"gasto_total", "num_compras"},
	})
	if err != nil {
		t.Fatalf("Query SQL coexistencia: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("filas SQL = %d", len(res.Rows))
	}
	approx(t, res.Rows[0][0], 472.5)
	approx(t, res.Rows[0][1], 10)

	// Un error de compilación de Metrx no rompe el motor.
	_, err = env.eng.PreviewMetrx(ctx, `EVALUATE SUMMARIZECOLUMNS(producto[nombre], "X", MEDIAN(compra[total]))`)
	assertErrCode(t, err, errs.CodeInvalidQuery)

	// Recargar el modelo invalida la caché y permite nuevas métricas de Metrx.
	metrxText := `EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total])`
	first, err := env.eng.QueryMetrx(ctx, metrxText)
	if err != nil {
		t.Fatal(err)
	}
	_ = first
	second, err := env.eng.QueryMetrx(ctx, metrxText)
	if err != nil {
		t.Fatal(err)
	}
	if !second.Cached {
		t.Fatal("la segunda consulta de Metrx debería estar cacheada")
	}
	if r := env.eng.Reload(); !r.OK {
		t.Fatalf("Reload: %+v", r)
	}
	third, err := env.eng.QueryMetrx(ctx, metrxText)
	if err != nil {
		t.Fatal(err)
	}
	if third.Cached {
		t.Error("tras recargar, la consulta de Metrx no debe venir de caché")
	}

	// Una expresión distinta (aunque use las mismas métricas) no comparte caché.
	res2, err := env.eng.QueryMetrx(ctx, `EVALUATE SUMMARIZECOLUMNS("Doble", [gasto_total] * 2)`)
	if err != nil {
		t.Fatal(err)
	}
	if got := res2.Rows[0][0]; !almostEqual(got, 945) {
		t.Errorf("Doble = %#v", got)
	}
	if res2.Cached {
		t.Error("texto de la Metrx distinto no debe compartir caché")
	}
}

func almostEqual(got any, want float64) bool {
	switch v := got.(type) {
	case float64:
		return math.Abs(v-want) < 1e-6
	case int64:
		return math.Abs(float64(v)-want) < 1e-6
	case int32:
		return math.Abs(float64(v)-want) < 1e-6
	case int:
		return math.Abs(float64(v)-want) < 1e-6
	}
	return false
}

func truthy(got any) bool {
	switch v := got.(type) {
	case bool:
		return v
	case int64:
		return v != 0
	case int32:
		return v != 0
	case int:
		return v != 0
	case float64:
		return v != 0
	}
	return false
}
