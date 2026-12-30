package resolver

import (
	"strings"
	"testing"

	"github.com/dosideveloper/semantic-engine/internal/catalog"
	"github.com/dosideveloper/semantic-engine/internal/dialect"
	"github.com/dosideveloper/semantic-engine/internal/errs"
	"github.com/dosideveloper/semantic-engine/internal/query"
)

const fixtureTMDL = `
connection local
	type: duckdb
	path: ":memory:"

connection ventas
	type: postgres
	host: localhost
	dbName: ventas
	user: app

table compra
	label: Compra
	source: local.main.compras
	column id
		dataType: int
	column fecha
		dataType: date
	column producto_id
		dataType: int
	column cantidad
		dataType: double
	column total
		dataType: double
	measure gasto_total = SUM(total)
	measure unidades_total = SUM(cantidad)
	measure ticket_promedio = SUM(total) / COUNT(DISTINCT compra.id)
	measure gasto_doble = gasto_total * 2
	measure num_compras = COUNT(*)
	measure gasto_metrx = SUM(compra[total])
		language: metrx
	segment desde_2026
		condition: fecha >= '2026-01-01'

table producto
	source: local.main.productos
	column id
		dataType: int
	column nombre
		dataType: string
	column categoria
		dataType: string
	column precio
		dataType: double
	measure precio_promedio = AVG(precio)

table receta
	source: local.main.recetas
	column id
		dataType: int
	column nombre
		dataType: string
	column tiempo_min
		dataType: int
	measure num_recetas = COUNT(*)
	measure tiempo_total = SUM(tiempo_min)

table receta_ingrediente
	source: local.main.receta_ingredientes
	column receta_id
		dataType: int
	column ingrediente_id
		dataType: int
	column cantidad
		dataType: double
	measure cantidad_total = SUM(cantidad)

table ingrediente
	source: local.main.ingredientes
	column id
		dataType: int
	column nombre
		dataType: string
	column unidad
		dataType: string
	measure num_ingredientes = COUNT(*)

table sucursal
	source: local.main.sucursales
	column id
		dataType: int
	column nombre
		dataType: string

relationship compra_producto
	fromColumn: compra.producto_id
	toColumn: producto.id
	fromCardinality: many
	toCardinality: one

relationship receta_receta_ingrediente
	fromColumn: receta.id
	toColumn: receta_ingrediente.receta_id
	fromCardinality: one
	toCardinality: many

relationship ingrediente_receta_ingrediente
	fromColumn: ingrediente.id
	toColumn: receta_ingrediente.ingrediente_id
	fromCardinality: one
	toCardinality: many
`

func fixture(t *testing.T) *Resolver {
	t.Helper()
	cat, err := catalog.Build(catalog.BuildOptions{
		Files: []catalog.SourceFile{{Name: "fixture.tmdl", Content: fixtureTMDL}},
	})
	if err != nil {
		t.Fatalf("build fixture: %v", err)
	}
	return New(cat)
}

func sqliteDialect(t *testing.T) dialect.Dialect {
	t.Helper()
	d, err := dialect.For("sqlite")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func assertCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("esperaba error %s, no hubo error", code)
	}
	e, ok := errs.As(err)
	if !ok {
		t.Fatalf("error no tipado: %v", err)
	}
	if e.Code != code {
		t.Fatalf("código = %s, esperaba %s (msg: %s)", e.Code, code, e.Message)
	}
}

func TestResolveGoldenBasic(t *testing.T) {
	r := fixture(t)
	plan, err := r.Resolve(query.Query{
		Entity:     "compra",
		Metrics:    []string{"gasto_total"},
		Dimensions: []string{"producto"},
		Filters:    []query.Filter{{Field: "fecha", Op: ">=", Value: "2026-01-01"}},
		OrderBy:    []query.OrderBy{{Field: "gasto_total", Desc: true}},
		Limit:      2,
	}, sqliteDialect(t))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	wantSQL := `SELECT "producto"."nombre" AS "producto", SUM("compra"."total") AS "gasto_total"
FROM "compras" AS "compra"
JOIN "productos" AS "producto" ON "compra"."producto_id" = "producto"."id"
WHERE ("compra"."fecha" >= ?)
GROUP BY "producto"."nombre"
ORDER BY "gasto_total" DESC
LIMIT 2`
	if plan.SQL != wantSQL {
		t.Errorf("SQL:\n%s\n--- esperado ---\n%s", plan.SQL, wantSQL)
	}
	if len(plan.Args) != 1 || plan.Args[0] != "2026-01-01" {
		t.Errorf("args = %#v", plan.Args)
	}
	if got := strings.Join(plan.Columns, ","); got != "producto,gasto_total" {
		t.Errorf("columns = %s", got)
	}
	if plan.Connection != "local" {
		t.Errorf("connection = %s", plan.Connection)
	}
	wantEnts := "compra,producto"
	if got := strings.Join(plan.Entities, ","); got != wantEnts {
		t.Errorf("entities = %s, want %s", got, wantEnts)
	}
	if plan.Fanout {
		t.Error("consulta muchos_a_uno no debería marcar fanout")
	}
}

func TestResolveMultiHopBFSAndFanout(t *testing.T) {
	r := fixture(t)
	plan, err := r.Resolve(query.Query{
		Entity:     "receta",
		Dimensions: []string{"ingrediente.nombre"},
		Metrics:    []string{"num_recetas"},
	}, sqliteDialect(t))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !plan.Fanout {
		t.Error("esperaba fanout por receta -> receta_ingrediente (uno_a_muchos)")
	}
	if !strings.Contains(plan.SQL, `JOIN "receta_ingredientes" AS "receta_ingrediente" ON "receta"."id" = "receta_ingrediente"."receta_id"`) {
		t.Errorf("falta join receta_ingrediente:\n%s", plan.SQL)
	}
	if !strings.Contains(plan.SQL, `JOIN "ingredientes" AS "ingrediente" ON "ingrediente"."id" = "receta_ingrediente"."ingrediente_id"`) {
		t.Errorf("falta join ingrediente:\n%s", plan.SQL)
	}
	if !strings.Contains(plan.SQL, `COUNT(DISTINCT "receta"."id") AS "num_recetas"`) {
		t.Errorf("COUNT(*) no fue reescrito a COUNT(DISTINCT):\n%s", plan.SQL)
	}
	if !strings.Contains(plan.SQL, `"ingrediente"."nombre" AS "ingrediente.nombre"`) {
		t.Errorf("dimensión mal aliasada:\n%s", plan.SQL)
	}
}

func TestResolveExplicitChain(t *testing.T) {
	r := fixture(t)
	plan, err := r.Resolve(query.Query{
		Entity:     "receta",
		Dimensions: []string{"receta_ingrediente.ingrediente.nombre"},
	}, sqliteDialect(t))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !strings.Contains(plan.SQL, `JOIN "ingredientes" AS "ingrediente"`) {
		t.Errorf("falta join explícito:\n%s", plan.SQL)
	}
	if len(plan.Columns) != 1 || plan.Columns[0] != "receta_ingrediente.ingrediente.nombre" {
		t.Errorf("columns = %v", plan.Columns)
	}
}

func TestResolveMetricDependencyExpansion(t *testing.T) {
	r := fixture(t)
	plan, err := r.Resolve(query.Query{
		Entity:  "compra",
		Metrics: []string{"gasto_doble", "ticket_promedio"},
	}, sqliteDialect(t))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !strings.Contains(plan.SQL, `(SUM("compra"."total")) * 2 AS "gasto_doble"`) {
		t.Errorf("métrica derivada mal expandida:\n%s", plan.SQL)
	}
	if !strings.Contains(plan.SQL, `SUM("compra"."total") / COUNT(DISTINCT "compra"."id") AS "ticket_promedio"`) {
		t.Errorf("ticket_promedio mal resuelto:\n%s", plan.SQL)
	}
	if strings.Contains(plan.SQL, "GROUP BY") {
		t.Errorf("sin dimensiones no debe haber GROUP BY:\n%s", plan.SQL)
	}
}

func TestResolveRelatedMetric(t *testing.T) {
	r := fixture(t)
	plan, err := r.Resolve(query.Query{
		Entity:     "compra",
		Dimensions: []string{"producto"},
		Metrics:    []string{"producto.precio_promedio"},
	}, sqliteDialect(t))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !strings.Contains(plan.SQL, `AVG("producto"."precio") AS "producto.precio_promedio"`) {
		t.Errorf("métrica de entidad relacionada mal resuelta:\n%s", plan.SQL)
	}
}

func TestResolveFilters(t *testing.T) {
	r := fixture(t)
	d := sqliteDialect(t)

	plan, err := r.Resolve(query.Query{
		Entity:  "compra",
		Metrics: []string{"gasto_total"},
		Filters: []query.Filter{
			{Field: "producto", Op: "contains", Value: "pan"},
			{Field: "id", Op: "in", Value: []any{float64(1), "2"}},
			{Field: "total", Op: "between", Value: []any{float64(1), 2.5}},
			{Field: "fecha", Op: "is_not_null"},
		},
	}, d)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	for _, part := range []string{
		`LOWER(CAST("producto"."nombre" AS TEXT)) LIKE LOWER(?)`,
		`"compra"."id" IN (?, ?)`,
		`"compra"."total" BETWEEN ? AND ?`,
		`"compra"."fecha" IS NOT NULL`,
	} {
		if !strings.Contains(plan.SQL, part) {
			t.Errorf("falta %q en SQL:\n%s", part, plan.SQL)
		}
	}
	if len(plan.Args) != 5 {
		t.Fatalf("args = %#v (esperaba 5)", plan.Args)
	}
	if plan.Args[0] != "%pan%" {
		t.Errorf("arg contains = %v", plan.Args[0])
	}
	if plan.Args[1] != int64(1) || plan.Args[2] != int64(2) {
		t.Errorf("args in = %#v", plan.Args[1:3])
	}
	if plan.Args[3] != float64(1) || plan.Args[4] != 2.5 {
		t.Errorf("args between = %#v", plan.Args[3:5])
	}

	// is_null
	plan, err = r.Resolve(query.Query{Entity: "compra", Metrics: []string{"num_compras"}, Filters: []query.Filter{{Field: "fecha", Op: "is_null"}}}, d)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.SQL, `"compra"."fecha" IS NULL`) || len(plan.Args) != 0 {
		t.Errorf("is_null mal generado:\n%s args=%v", plan.SQL, plan.Args)
	}

	// not_contains / starts_with / ends_with
	plan, err = r.Resolve(query.Query{Entity: "compra", Metrics: []string{"num_compras"}, Filters: []query.Filter{
		{Field: "producto", Op: "not_contains", Value: "x"},
		{Field: "producto", Op: "starts_with", Value: "pan"},
		{Field: "producto", Op: "ends_with", Value: "ita"},
	}}, d)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.SQL, "NOT (LOWER(CAST(") {
		t.Errorf("not_contains:\n%s", plan.SQL)
	}
	if len(plan.Args) != 3 || plan.Args[1] != "pan%" || plan.Args[2] != "%ita" {
		t.Errorf("args = %#v", plan.Args)
	}
}

func TestResolveFilterErrors(t *testing.T) {
	r := fixture(t)
	d := sqliteDialect(t)

	_, err := r.Resolve(query.Query{Entity: "compra", Metrics: []string{"num_compras"}, Filters: []query.Filter{{Field: "total", Op: "DROP", Value: 1}}}, d)
	assertCode(t, err, errs.CodeInvalidFilter)

	_, err = r.Resolve(query.Query{Entity: "compra", Metrics: []string{"num_compras"}, Filters: []query.Filter{{Field: "total; DROP TABLE compras", Op: "=", Value: 1}}}, d)
	assertCode(t, err, errs.CodeInvalidFilter)

	_, err = r.Resolve(query.Query{Entity: "compra", Metrics: []string{"num_compras"}, Filters: []query.Filter{{Field: "no_existe", Op: "=", Value: 1}}}, d)
	assertCode(t, err, errs.CodeInvalidFilter)

	_, err = r.Resolve(query.Query{Entity: "compra", Metrics: []string{"num_compras"}, Filters: []query.Filter{{Field: "id", Op: "=", Value: "abc"}}}, d)
	assertCode(t, err, errs.CodeInvalidFilter)

	_, err = r.Resolve(query.Query{Entity: "compra", Metrics: []string{"num_compras"}, Filters: []query.Filter{{Field: "id", Op: "in", Value: "no-lista"}}}, d)
	assertCode(t, err, errs.CodeInvalidFilter)

	_, err = r.Resolve(query.Query{Entity: "compra", Metrics: []string{"num_compras"}, Filters: []query.Filter{{Field: "total", Op: "between", Value: []any{1}}}}, d)
	assertCode(t, err, errs.CodeInvalidFilter)
}

func TestResolveSegments(t *testing.T) {
	r := fixture(t)
	plan, err := r.Resolve(query.Query{
		Entity:   "compra",
		Metrics:  []string{"gasto_total"},
		Segments: []string{"desde_2026"},
	}, sqliteDialect(t))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !strings.Contains(plan.SQL, `WHERE ("compra"."fecha" >= '2026-01-01')`) {
		t.Errorf("segmento no aplicado:\n%s", plan.SQL)
	}
	if len(plan.Args) != 0 {
		t.Errorf("segmento no debe agregar args: %v", plan.Args)
	}
	_, err = r.Resolve(query.Query{Entity: "compra", Metrics: []string{"gasto_total"}, Segments: []string{"nope"}}, sqliteDialect(t))
	assertCode(t, err, errs.CodeSegmentNotFound)
}

func TestResolveGranularity(t *testing.T) {
	r := fixture(t)
	plan, err := r.Resolve(query.Query{
		Entity:     "compra",
		Dimensions: []string{"fecha:month"},
		Metrics:    []string{"gasto_total"},
	}, sqliteDialect(t))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	wantExpr := `strftime('%Y-%m-01', "compra"."fecha")`
	if !strings.Contains(plan.SQL, wantExpr+` AS "fecha:month"`) {
		t.Errorf("DateTrunc sqlite no aplicado:\n%s", plan.SQL)
	}
	if !strings.Contains(plan.SQL, "GROUP BY "+wantExpr) {
		t.Errorf("GROUP BY sin DateTrunc:\n%s", plan.SQL)
	}
	_, err = r.Resolve(query.Query{Entity: "compra", Dimensions: []string{"total:month"}}, sqliteDialect(t))
	assertCode(t, err, errs.CodeInvalidQuery)
}

func TestResolvePostgresDialectPlaceholdersAndSchema(t *testing.T) {
	r := fixture(t)
	pg, _ := dialect.For("postgres")
	plan, err := r.Resolve(query.Query{
		Entity:  "compra",
		Metrics: []string{"gasto_total"},
		Filters: []query.Filter{{Field: "fecha", Op: ">=", Value: "2026-01-01"}, {Field: "total", Op: ">", Value: 10}},
	}, pg)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !strings.Contains(plan.SQL, `FROM "main"."compras" AS "compra"`) {
		t.Errorf("esquema no incluido en postgres:\n%s", plan.SQL)
	}
	if !strings.Contains(plan.SQL, `"compra"."fecha" >= $1`) || !strings.Contains(plan.SQL, `"compra"."total" > $2`) {
		t.Errorf("placeholders postgres mal generados:\n%s", plan.SQL)
	}
}

func TestResolveErrors(t *testing.T) {
	r := fixture(t)
	d := sqliteDialect(t)

	_, err := r.Resolve(query.Query{}, d)
	assertCode(t, err, errs.CodeInvalidQuery)

	_, err = r.Resolve(query.Query{Entity: "desconocida", Metrics: []string{"x"}}, d)
	assertCode(t, err, errs.CodeEntityNotFound)

	_, err = r.Resolve(query.Query{Entity: "compra"}, d)
	assertCode(t, err, errs.CodeInvalidQuery)

	_, err = r.Resolve(query.Query{Entity: "compra", Metrics: []string{"no_existe"}}, d)
	assertCode(t, err, errs.CodeMetricNotFound)

	_, err = r.Resolve(query.Query{Entity: "compra", Dimensions: []string{"no_existe"}}, d)
	assertCode(t, err, errs.CodeDimensionNotFound)

	_, err = r.Resolve(query.Query{Entity: "compra", Dimensions: []string{"total"}, Metrics: []string{"total"}}, d)
	assertCode(t, err, errs.CodeInvalidQuery)

	_, err = r.Resolve(query.Query{Entity: "compra", Metrics: []string{"gasto_total"}, Limit: -1}, d)
	assertCode(t, err, errs.CodeInvalidQuery)

	_, err = r.Resolve(query.Query{Entity: "compra", Metrics: []string{"gasto_total"}, OrderBy: []query.OrderBy{{Field: "no_existe"}}}, d)
	assertCode(t, err, errs.CodeFieldNotFound)

	// entidad sin relación alcanzable
	_, err = r.Resolve(query.Query{Entity: "compra", Dimensions: []string{"sucursal.id"}}, d)
	assertCode(t, err, errs.CodeJoinImpossible)

	_, err = r.Resolve(query.Query{Entity: "receta", Dimensions: []string{"producto"}}, d)
	assertCode(t, err, errs.CodeDimensionNotFound)
}

func TestResolveCrossConnectionJoinImpossible(t *testing.T) {
	modelText := `
connection local
	type: duckdb
	path: ":memory:"

connection ventas
	type: postgres
	host: localhost
	dbName: ventas
	user: app

table compra
	source: local.main.compras
	column id
		dataType: int
	column producto_id
		dataType: int
	measure total = COUNT(*)

table producto
	source: ventas.public.productos
	column id
		dataType: int
	column nombre
		dataType: string

relationship compra_producto
	fromColumn: compra.producto_id
	toColumn: producto.id
	fromCardinality: many
	toCardinality: one
`
	cat, err := catalog.Build(catalog.BuildOptions{Files: []catalog.SourceFile{{Name: "m.tmdl", Content: modelText}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(cat).Resolve(query.Query{Entity: "compra", Dimensions: []string{"producto"}}, sqliteDialect(t))
	assertCode(t, err, errs.CodeJoinImpossible)
	if !strings.Contains(err.Error(), "cross-DB") {
		t.Errorf("mensaje poco claro: %v", err)
	}
}

func TestResolveOrderByDimensionExpr(t *testing.T) {
	r := fixture(t)
	plan, err := r.Resolve(query.Query{
		Entity:     "compra",
		Dimensions: []string{"producto"},
		Metrics:    []string{"gasto_total"},
		OrderBy:    []query.OrderBy{{Field: "producto.categoria", Desc: true}},
	}, sqliteDialect(t))
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !strings.Contains(plan.SQL, "ORDER BY "+`"producto"."categoria"`+" DESC") {
		t.Errorf("ORDER BY mal resuelto:\n%s", plan.SQL)
	}
}
