package engine_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/dosideveloper/semantic-engine/internal/errs"
	"github.com/dosideveloper/semantic-engine/pkg/engine"
)

type testEnv struct {
	eng       *engine.Engine
	modelPath string
	content   string
}

func newTestEnv(t *testing.T, cacheTTL time.Duration) *testEnv {
	t.Helper()
	csvAbs, err := filepath.Abs("../../examples/recipes/data")
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.ToSlash(filepath.Join(t.TempDir(), "recipes.duckdb"))
	transform := func(content string) string {
		content = strings.ReplaceAll(content, `path: "../data/recipes.duckdb"`, fmt.Sprintf(`path: "%s"`, dbPath))
		content = strings.ReplaceAll(content, `csvDir: "../data"`, fmt.Sprintf(`csvDir: "%s"`, filepath.ToSlash(csvAbs)))
		return content
	}
	modelsDir := filepath.Join(t.TempDir(), "models")
	copyTMDLTree(t, "../../examples/recipes/models", modelsDir, transform)
	eng, err := engine.New(engine.Config{ModelsPath: modelsDir, CacheTTL: cacheTTL})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	return &testEnv{
		eng:       eng,
		modelPath: filepath.Join(modelsDir, "tables", "compra.tmdl"),
		content:   combineTMDL(t, modelsDir),
	}
}

func copyTMDLTree(t *testing.T, src, dst string, transform func(string) string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		content := string(data)
		if transform != nil {
			content = transform(content)
		}
		return os.WriteFile(target, []byte(content), 0o644)
	})
	if err != nil {
		t.Fatalf("copiar modelo de ejemplo: %v", err)
	}
}

func combineTMDL(t *testing.T, dir string) string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.EqualFold(filepath.Ext(d.Name()), ".tmdl") {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	var b strings.Builder
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(dir, p)
		b.WriteString("// --- " + filepath.ToSlash(rel) + " ---\n")
		b.Write(data)
		if !strings.HasSuffix(string(data), "\n") {
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func assertErrCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("esperaba error %s, no hubo error", code)
	}
	var e *errs.Error
	if !errors.As(err, &e) {
		t.Fatalf("error no tipado: %v", err)
	}
	if e.Code != code {
		t.Fatalf("código = %s, esperaba %s (%s)", e.Code, code, e.Message)
	}
}

func rowMap(t *testing.T, res *engine.Result) map[string][]any {
	t.Helper()
	out := map[string][]any{}
	for _, row := range res.Rows {
		if len(row) < 2 {
			t.Fatalf("fila inesperada: %#v", row)
		}
		key := fmt.Sprint(row[0])
		out[key] = row
	}
	return out
}

func approx(t *testing.T, got any, want float64) {
	t.Helper()
	f, ok := got.(float64)
	if !ok {
		if i, ok2 := got.(int64); ok2 {
			f = float64(i)
		} else {
			t.Fatalf("no es número: %#v (%T)", got, got)
		}
	}
	if math.Abs(f-want) > 1e-6 {
		t.Errorf("valor = %v, esperaba %v", f, want)
	}
}

func TestQueryExampleEndToEnd(t *testing.T) {
	env := newTestEnv(t, 0)
	ctx := context.Background()

	if n := len(env.eng.Catalog().Entities()); n != 5 {
		t.Fatalf("entidades = %d", n)
	}

	q := engine.Query{
		Entity:     "compra",
		Metrics:    []string{"gasto_total"},
		Dimensions: []string{"producto"},
		Filters:    []engine.Filter{{Field: "fecha", Op: ">=", Value: "2026-01-01"}},
		OrderBy:    []engine.OrderBy{{Field: "gasto_total", Desc: true}},
	}
	res, err := env.eng.Query(ctx, q)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if res.Cached {
		t.Error("primera consulta no debe venir de caché")
	}
	if got := strings.Join(res.Columns, ","); got != "producto,gasto_total" {
		t.Errorf("columns = %s", got)
	}
	if len(res.Rows) != 5 {
		t.Fatalf("filas = %d: %#v", len(res.Rows), res.Rows)
	}
	want := []struct {
		producto string
		total    float64
	}{
		{"Pan", 145.5}, {"Leche", 107}, {"Café", 80}, {"Arroz", 60}, {"Aceite", 55},
	}
	for i, w := range want {
		if res.Rows[i][0] != w.producto {
			t.Errorf("fila %d producto = %v, esperaba %s", i, res.Rows[i][0], w.producto)
		}
		approx(t, res.Rows[i][1], w.total)
	}
	if res.SQL == "" || !strings.Contains(res.SQL, "JOIN") {
		t.Errorf("SQL inesperado: %s", res.SQL)
	}
	if res.ElapsedMS < 1 || res.DurationMS < 1 {
		t.Errorf("tiempos inválidos: %+v", res)
	}

	// Segunda consulta idéntica -> caché
	res2, err := env.eng.Query(ctx, q)
	if err != nil {
		t.Fatalf("Query cached: %v", err)
	}
	if !res2.Cached {
		t.Error("segunda consulta idéntica debe venir de caché")
	}
	if len(res2.Rows) != len(res.Rows) || res2.Rows[0][0] != res.Rows[0][0] {
		t.Errorf("resultado cacheado distinto: %#v", res2.Rows)
	}
	if res2.SQL != res.SQL {
		t.Errorf("SQL cacheado distinto")
	}

	// Consulta distinta -> no caché
	q3 := q
	q3.Filters = []engine.Filter{{Field: "fecha", Op: ">=", Value: "2026-01-01"}, {Field: "fecha", Op: "<", Value: "2026-02-01"}}
	res3, err := env.eng.Query(ctx, q3)
	if err != nil {
		t.Fatalf("Query rango enero: %v", err)
	}
	if res3.Cached {
		t.Error("consulta distinta no debe venir de caché")
	}
	m := rowMap(t, res3)
	if len(m) != 3 {
		t.Fatalf("enero debería tener 3 productos, got %d: %#v", len(m), res3.Rows)
	}
	approx(t, m["Pan"][1], 120.5)
	approx(t, m["Leche"][1], 89)
	approx(t, m["Café"][1], 80)
}

func TestQueryAggregatesAndSegments(t *testing.T) {
	env := newTestEnv(t, 0)
	ctx := context.Background()

	res, err := env.eng.Query(ctx, engine.Query{
		Entity:   "compra",
		Metrics:  []string{"gasto_total", "ticket_promedio", "num_compras"},
		Segments: []string{"desde_2026"},
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(res.Rows) != 1 {
		t.Fatalf("esperaba 1 fila: %#v", res.Rows)
	}
	row := res.Rows[0]
	approx(t, row[0], 447.5)
	approx(t, row[1], 447.5/9)
	if fmt.Sprint(row[2]) != "9" {
		t.Errorf("num_compras = %#v", row[2])
	}

	// Sin segmento incluye la compra de 2025
	res, err = env.eng.Query(ctx, engine.Query{Entity: "compra", Metrics: []string{"gasto_total", "num_compras"}})
	if err != nil {
		t.Fatal(err)
	}
	approx(t, res.Rows[0][0], 472.5)
	if fmt.Sprint(res.Rows[0][1]) != "10" {
		t.Errorf("num_compras total = %#v", res.Rows[0][1])
	}
}

func TestQueryFanoutAndMultiHop(t *testing.T) {
	env := newTestEnv(t, 0)
	ctx := context.Background()

	// Sin dimensiones no hay join ni fanout
	res, err := env.eng.Query(ctx, engine.Query{Entity: "receta", Metrics: []string{"num_recetas"}})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(res.Rows[0][0]) != "5" {
		t.Errorf("num_recetas = %#v", res.Rows[0][0])
	}

	// Con dimensión de ingrediente (2 saltos): COUNT(*) -> COUNT(DISTINCT receta.id)
	res, err = env.eng.Query(ctx, engine.Query{
		Entity:     "receta",
		Dimensions: []string{"ingrediente.nombre"},
		Metrics:    []string{"num_recetas"},
		OrderBy:    []engine.OrderBy{{Field: "ingrediente.nombre"}},
	})
	if err != nil {
		t.Fatalf("Query fanout: %v", err)
	}
	if len(res.Rows) != 9 {
		t.Fatalf("esperaba 9 filas (una por ingrediente), got %d: %#v", len(res.Rows), res.Rows)
	}
	for _, row := range res.Rows {
		if fmt.Sprint(row[1]) != "1" {
			t.Errorf("cada ingrediente aparece en una receta; fila = %#v", row)
		}
	}
	if !strings.Contains(res.SQL, `COUNT(DISTINCT "receta"."id")`) {
		t.Errorf("no se reescribió COUNT(*):\n%s", res.SQL)
	}

	// Segmento en entidad receta
	res, err = env.eng.Query(ctx, engine.Query{Entity: "receta", Metrics: []string{"num_recetas"}, Segments: []string{"rapidas"}})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(res.Rows[0][0]) != "3" {
		t.Errorf("recetas rápidas = %#v", res.Rows[0][0])
	}
}

func TestQueryTimeGranularity(t *testing.T) {
	env := newTestEnv(t, 0)
	ctx := context.Background()
	res, err := env.eng.Query(ctx, engine.Query{
		Entity:     "compra",
		Dimensions: []string{"fecha:month"},
		Metrics:    []string{"gasto_total"},
		Filters:    []engine.Filter{{Field: "fecha", Op: ">=", Value: "2026-01-01"}},
		OrderBy:    []engine.OrderBy{{Field: "fecha:month"}},
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(res.Rows) != 3 {
		t.Fatalf("meses = %d: %#v", len(res.Rows), res.Rows)
	}
	want := []struct {
		mes   string
		total float64
	}{{"2026-01-01", 289.5}, {"2026-02-01", 133}, {"2026-03-01", 25}}
	for i, w := range want {
		if fmt.Sprint(res.Rows[i][0]) != w.mes {
			t.Errorf("mes %d = %v, esperaba %s", i, res.Rows[i][0], w.mes)
		}
		approx(t, res.Rows[i][1], w.total)
	}
}

func TestQueryParametrizationAndErrors(t *testing.T) {
	env := newTestEnv(t, 0)
	ctx := context.Background()

	// Intento de inyección en el valor: se parametriza, no ejecuta SQL.
	res, err := env.eng.Query(ctx, engine.Query{
		Entity:  "compra",
		Metrics: []string{"num_compras"},
		Filters: []engine.Filter{{Field: "producto", Op: "contains", Value: "x' OR 1=1 --"}},
	})
	if err != nil {
		t.Fatalf("Query con valor sospechoso no debería fallar: %v", err)
	}
	if fmt.Sprint(res.Rows[0][0]) != "0" {
		t.Errorf("se esperaban 0 coincidencias, got %#v", res.Rows)
	}
	// La tabla sigue intacta.
	res, err = env.eng.Query(ctx, engine.Query{Entity: "compra", Metrics: []string{"num_compras"}})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(res.Rows[0][0]) != "10" {
		t.Errorf("tabla alterada: %#v", res.Rows)
	}

	// Inyección en nombre de campo: rechazada por catálogo/allowlist
	_, err = env.eng.Query(ctx, engine.Query{
		Entity:  "compra",
		Metrics: []string{"num_compras"},
		Filters: []engine.Filter{{Field: "total; DROP TABLE compras", Op: "=", Value: 1}},
	})
	assertErrCode(t, err, errs.CodeInvalidFilter)

	// Entidad inexistente
	_, err = env.eng.Query(ctx, engine.Query{Entity: "fantasma", Metrics: []string{"x"}})
	assertErrCode(t, err, errs.CodeEntityNotFound)

	// Métrica inexistente
	_, err = env.eng.Query(ctx, engine.Query{Entity: "compra", Metrics: []string{"nope"}})
	assertErrCode(t, err, errs.CodeMetricNotFound)

	// Consulta vacía
	_, err = env.eng.Query(ctx, engine.Query{Entity: "compra"})
	assertErrCode(t, err, errs.CodeInvalidQuery)

	// Conexión forzada inexistente
	_, err = env.eng.Query(ctx, engine.Query{Entity: "compra", Metrics: []string{"num_compras"}, Connection: "nope"})
	assertErrCode(t, err, errs.CodeConnectionMissing)
}

func TestCacheDisabled(t *testing.T) {
	env := newTestEnv(t, -1)
	ctx := context.Background()
	q := engine.Query{Entity: "compra", Metrics: []string{"num_compras"}}
	for i := 0; i < 2; i++ {
		res, err := env.eng.Query(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		if res.Cached {
			t.Errorf("consulta %d: caché deshabilitada no debe devolver cached=true", i)
		}
	}
}

func TestReloadTMDLAndInvalidPreservesCatalog(t *testing.T) {
	env := newTestEnv(t, 0)
	ctx := context.Background()

	// Cachar una consulta
	if _, err := env.eng.Query(ctx, engine.Query{Entity: "compra", Metrics: []string{"gasto_total"}}); err != nil {
		t.Fatal(err)
	}

	// TMDL inválido -> ok=false, catálogo anterior intacto
	bad := env.eng.ReloadTMDL("entidades:\n  compra: [\n")
	if bad.OK {
		t.Fatal("TMDL inválido no debe recargar")
	}
	if bad.Error == "" || len(bad.Errors) == 0 {
		t.Errorf("se esperaba mensaje de error: %+v", bad)
	}
	res, err := env.eng.Query(ctx, engine.Query{Entity: "compra", Metrics: []string{"gasto_total"}})
	if err != nil {
		t.Fatalf("el catálogo previo debe conservarse: %v", err)
	}
	if !res.Cached {
		t.Error("la recarga fallida no debe alterar el catálogo ni la caché previos")
	}

	// Modelo válido modificado: renombra métrica gasto_total -> gasto_total_v2
	modified := strings.Replace(env.content, "measure gasto_total =", "measure gasto_total_v2 =", 1)
	if modified == env.content {
		t.Fatal("no se pudo preparar el TMDL modificado")
	}
	ok := env.eng.ReloadTMDL(modified)
	if !ok.OK || ok.Entities != 5 {
		t.Fatalf("ReloadTMDL válido falló: %+v", ok)
	}
	_, err = env.eng.Query(ctx, engine.Query{Entity: "compra", Metrics: []string{"gasto_total"}})
	assertErrCode(t, err, errs.CodeMetricNotFound)
	res, err = env.eng.Query(ctx, engine.Query{Entity: "compra", Metrics: []string{"gasto_total_v2"}})
	if err != nil {
		t.Fatalf("métrica nueva no funciona: %v", err)
	}
	approx(t, res.Rows[0][0], 472.5)
	if res.Cached {
		t.Error("la caché debe limpiarse al recargar")
	}

	// TMDL vacío
	if r := env.eng.ReloadTMDL("   "); r.OK {
		t.Error("TMDL vacío no debe ser válido")
	}
}

func TestReloadFromDisk(t *testing.T) {
	env := newTestEnv(t, 0)
	ctx := context.Background()
	src, err := os.ReadFile(env.modelPath)
	if err != nil {
		t.Fatal(err)
	}
	modified := strings.Replace(string(src), "measure gasto_total =", "measure gasto_total_disco =", 1)
	if modified == string(src) {
		t.Fatal("no se pudo preparar el TMDL modificado")
	}
	if err := os.WriteFile(env.modelPath, []byte(modified), 0o644); err != nil {
		t.Fatal(err)
	}
	r := env.eng.Reload()
	if !r.OK || r.Entities != 5 {
		t.Fatalf("Reload desde disco: %+v", r)
	}
	if _, err := env.eng.Query(ctx, engine.Query{Entity: "compra", Metrics: []string{"gasto_total_disco"}}); err != nil {
		t.Fatalf("métrica recargada no funciona: %v", err)
	}

	// Escribir TMDL inválido y recargar: falla y conserva el catálogo válido
	if err := os.WriteFile(env.modelPath, []byte("entidades: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r = env.eng.Reload()
	if r.OK {
		t.Fatal("Reload con TMDL inválido no debe tener éxito")
	}
	if _, err := env.eng.Query(ctx, engine.Query{Entity: "compra", Metrics: []string{"gasto_total_disco"}}); err != nil {
		t.Fatalf("catálogo previo no se conservó: %v", err)
	}
}

func TestPreviewDoesNotExecute(t *testing.T) {
	env := newTestEnv(t, 0)
	preview, err := env.eng.Preview(context.Background(), engine.Query{
		Entity:     "compra",
		Metrics:    []string{"gasto_total"},
		Dimensions: []string{"producto"},
		Filters:    []engine.Filter{{Field: "fecha", Op: ">=", Value: "2026-01-01"}},
	})
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if !strings.Contains(preview.SQL, `JOIN "productos" AS "producto"`) {
		t.Errorf("SQL preview = %s", preview.SQL)
	}
	if preview.Connection != "local" {
		t.Errorf("connection = %s", preview.Connection)
	}
	if len(preview.Args) != 1 {
		t.Errorf("args = %#v", preview.Args)
	}
	if len(preview.Columns) != 2 {
		t.Errorf("columns = %#v", preview.Columns)
	}
}

func TestConnectionsLifecycle(t *testing.T) {
	env := newTestEnv(t, 0)
	ctx := context.Background()

	list := env.eng.Connections(ctx)
	if len(list) != 1 || list[0].ID != "local" || list[0].Kind != "duckdb" {
		t.Fatalf("connections = %+v", list)
	}
	if list[0].Status != "ok" {
		t.Errorf("status local = %q", list[0].Status)
	}
	if err := env.eng.TestConnection(ctx, "local"); err != nil {
		t.Errorf("TestConnection local: %v", err)
	}
	err := env.eng.TestConnection(ctx, "no_existe")
	assertErrCode(t, err, errs.CodeConnectionMissing)

	created, err := env.eng.CreateConnection(ctx, engine.CreateConnectionInput{Name: "nueva", Kind: "duckdb"})
	if err != nil {
		t.Fatalf("CreateConnection: %v", err)
	}
	if created.ID != "nueva" || created.Kind != "duckdb" {
		t.Errorf("created = %+v", created)
	}
	_, err = env.eng.CreateConnection(ctx, engine.CreateConnectionInput{Name: "nueva", Kind: "duckdb"})
	assertErrCode(t, err, errs.CodeConnectionExists)
	_, err = env.eng.CreateConnection(ctx, engine.CreateConnectionInput{Name: "mala", Kind: "oracle"})
	assertErrCode(t, err, errs.CodeInvalidConfig)
	_, err = env.eng.CreateConnection(ctx, engine.CreateConnectionInput{Name: " ", Kind: "duckdb"})
	assertErrCode(t, err, errs.CodeInvalidConfig)

	list = env.eng.Connections(ctx)
	found := false
	for _, c := range list {
		if c.ID == "nueva" {
			found = true
		}
	}
	if !found {
		t.Errorf("conexión nueva no aparece en list: %+v", list)
	}
	if err := env.eng.TestConnection(ctx, "nueva"); err != nil {
		t.Errorf("TestConnection nueva: %v", err)
	}
}

func TestDialectsAndFormatError(t *testing.T) {
	env := newTestEnv(t, 0)
	dialects := env.eng.Dialects()
	joined := strings.Join(dialects, ",")
	for _, want := range []string{"duckdb", "postgres", "mysql"} {
		if !strings.Contains(joined, want) {
			t.Errorf("falta dialecto %s en %v", want, dialects)
		}
	}
	msg := engine.FormatError(errs.New(errs.CodeModelInvalid, "modelo malo").WithDetails([]string{"error 1", "error 2"}))
	if !strings.Contains(msg, "MODEL_INVALID") || !strings.Contains(msg, "error 1") {
		t.Errorf("FormatError = %q", msg)
	}
	if engine.FormatError(nil) != "" {
		t.Error("FormatError(nil) debe ser vacío")
	}
}
