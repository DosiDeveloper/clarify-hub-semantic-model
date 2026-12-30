package catalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dosideveloper/semantic-engine/internal/errs"
)

const exampleModels = "../../examples/recipes/models"

func TestLoadExampleModel(t *testing.T) {
	cat, err := LoadDir(exampleModels, "")
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	ents := cat.Entities()
	if len(ents) != 5 {
		t.Fatalf("esperaba 5 entidades, got %d", len(ents))
	}
	compra, ok := cat.Entity("compra")
	if !ok {
		t.Fatal("falta entidad compra")
	}
	if compra.Fuente != "local.main.compras" {
		t.Errorf("fuente compra = %q", compra.Fuente)
	}
	if _, ok := compra.Metric("gasto_total"); !ok {
		t.Error("falta métrica gasto_total")
	}
	if _, ok := compra.Segment("desde_2026"); !ok {
		t.Error("falta segmento desde_2026")
	}
	// Grafo bidireccional
	edges := cat.Edges("compra")
	found := false
	for _, e := range edges {
		if e.To == "producto" && e.Forward && !e.Fanout {
			found = true
		}
	}
	if !found {
		t.Errorf("arista compra->producto muchos_a_uno no encontrada: %+v", edges)
	}
	rev := cat.Edges("producto")
	foundRev := false
	for _, e := range rev {
		if e.To == "compra" && !e.Forward && e.Fanout {
			foundRev = true
		}
	}
	if !foundRev {
		t.Errorf("arista inversa producto->compra (fanout) no encontrada: %+v", rev)
	}

	ref, conn, err := cat.ResolveSource(compra, "")
	if err != nil {
		t.Fatalf("ResolveSource: %v", err)
	}
	if ref.Connection != "local" || ref.Schema != "main" || ref.Table != "compras" {
		t.Errorf("ref = %+v", ref)
	}
	if conn.Tipo != "duckdb" {
		t.Errorf("conn tipo = %q", conn.Tipo)
	}
}

func TestCatalogViewAndSearch(t *testing.T) {
	cat, err := LoadDir(exampleModels, "")
	if err != nil {
		t.Fatal(err)
	}
	view := cat.View()
	if len(view.Entities) != 5 {
		t.Fatalf("view entities = %d", len(view.Entities))
	}
	var compra EntityView
	for _, e := range view.Entities {
		if e.Name == "compra" {
			compra = e
		}
	}
	if compra.Label == "" {
		t.Error("etiqueta de compra vacía")
	}
	foundProdDim := false
	for _, d := range compra.Dimensions {
		if d.Name == "producto" && d.Field == "nombre" {
			foundProdDim = true
		}
	}
	if !foundProdDim {
		t.Errorf("dimensión de relación producto no encontrada: %+v", compra.Dimensions)
	}
	foundMetric := false
	for _, m := range compra.Metrics {
		if m.Name == "gasto_total" && m.Formula == "SUM(total)" {
			foundMetric = true
		}
	}
	if !foundMetric {
		t.Errorf("métrica gasto_total no encontrada en view: %+v", compra.Metrics)
	}

	// Búsqueda por nombre de métrica
	res := cat.Search("gasto_total")
	if len(res.Entities) != 1 || res.Entities[0].Name != "compra" {
		t.Fatalf("Search(gasto_total) = %+v", res)
	}
	if len(res.Entities[0].Metrics) != 1 || res.Entities[0].Metrics[0].Name != "gasto_total" {
		t.Errorf("métricas filtradas = %+v", res.Entities[0].Metrics)
	}

	// Búsqueda de entidad completa
	res = cat.Search("receta")
	names := map[string]bool{}
	for _, e := range res.Entities {
		names[e.Name] = true
	}
	if !names["receta"] || !names["receta_ingrediente"] {
		t.Errorf("Search(receta) debería incluir receta y receta_ingrediente: %v", names)
	}

	// Sin acentos
	if got := cat.Search("categoria"); len(got.Entities) == 0 {
		t.Error("Search(categoria) debería encontrar Categoría")
	}

	hits := cat.FindField("gasto")
	if len(hits) == 0 {
		t.Error("FindField(gasto) vacío")
	}
}

func TestBuildValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		tmdl string
		want string
	}{
		{
			name: "duplicado entre archivos",
			tmdl: "",
			want: "duplicada",
		},
		{
			name: "tipo de campo inválido",
			tmdl: `
table venta
	source: local.main.ventas
	column id
		dataType: entero
	measure total = SUM(id)
`,
			want: "tipo",
		},
		{
			name: "relación a entidad inexistente",
			tmdl: `
table venta
	source: local.main.ventas
	column id
		dataType: int

relationship venta_fantasma
	fromColumn: venta.id
	toColumn: fantasma.id
	fromCardinality: many
	toCardinality: one
`,
			want: "inexistente",
		},
		{
			name: "on inválido",
			tmdl: `
table venta
	source: local.main.ventas
	column id
		dataType: int

table producto
	source: local.main.productos
	column id
		dataType: int

relationship venta_producto
	fromColumn: venta.id
	toColumn: producto.no_existe
`,
			want: "on",
		},
		{
			name: "fórmula vacía",
			tmdl: `
table venta
	source: local.main.ventas
	column id
		dataType: int
	measure total =
`,
			want: "fórmula vacía",
		},
		{
			name: "dependencia circular",
			tmdl: `
table venta
	source: local.main.ventas
	column id
		dataType: int
	measure a = SUM(id)
		dependsOn: b
	measure b = MAX(id)
		dependsOn: a
`,
			want: "circulares",
		},
		{
			name: "conexión desconocida en fuente",
			tmdl: `
connection local
	type: duckdb
	path: ":memory:"

table venta
	source: otra.main.ventas
	column id
		dataType: int
`,
			want: "conexión inexistente",
		},
		{
			name: "tmdl inválido",
			tmdl: "entidades: [\n",
			want: "TMDL inválido",
		},
		{
			name: "sin campos",
			tmdl: `
table venta
	source: local.main.ventas
	measure total = COUNT(*)
`,
			want: "al menos un campo",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var files []SourceFile
			if tc.name == "duplicado entre archivos" {
				tmdlText := `
table venta
	source: local.main.ventas
	column id
		dataType: int
`
				files = []SourceFile{
					{Name: "a.tmdl", Content: tmdlText},
					{Name: "b.tmdl", Content: tmdlText},
				}
			} else {
				files = []SourceFile{{Name: "model.tmdl", Content: tc.tmdl}}
			}
			_, err := Build(BuildOptions{Files: files})
			if err == nil {
				t.Fatalf("esperaba error")
			}
			e, ok := errs.As(err)
			if !ok || e.Code != errs.CodeModelInvalid {
				t.Fatalf("esperaba MODEL_INVALID, got %v", err)
			}
			issues, _ := e.Details.([]string)
			joined := strings.Join(issues, " | ")
			if !strings.Contains(joined, tc.want) {
				t.Errorf("issues = %q, esperaba contener %q", joined, tc.want)
			}
		})
	}
}

func TestLoadDirWithConnectionsFile(t *testing.T) {
	dir := t.TempDir()
	models := filepath.Join(dir, "models")
	if err := os.MkdirAll(models, 0o755); err != nil {
		t.Fatal(err)
	}
	model := `
table compra
	source: ventas.public.compras
	column id
		dataType: int
	column total
		dataType: double
	measure total = SUM(total)
`
	if err := os.WriteFile(filepath.Join(models, "m.tmdl"), []byte(model), 0o644); err != nil {
		t.Fatal(err)
	}
	connPath := filepath.Join(dir, "connections.tmdl")
	conn := `
connection ventas
	type: postgres
	host: localhost
	dbName: ventas
	user: app
`
	if err := os.WriteFile(connPath, []byte(conn), 0o644); err != nil {
		t.Fatal(err)
	}
	cat, err := LoadDir(models, connPath)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	ent, _ := cat.Entity("compra")
	ref, c, err := cat.ResolveSource(ent, "")
	if err != nil {
		t.Fatal(err)
	}
	if ref.Connection != "ventas" || ref.Schema != "public" || ref.Table != "compras" {
		t.Errorf("ref = %+v", ref)
	}
	if c.Tipo != "postgres" {
		t.Errorf("tipo = %q", c.Tipo)
	}
}

func TestResolveSourceTwoParts(t *testing.T) {
	cat, err := Build(BuildOptions{
		Files: []SourceFile{{Name: "m.tmdl", Content: `
connection local
	type: duckdb
	path: ":memory:"

table venta
	source: local.ventas
	column id
		dataType: int
`}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ent, _ := cat.Entity("venta")
	ref, _, err := cat.ResolveSource(ent, "")
	if err != nil {
		t.Fatal(err)
	}
	if ref.Connection != "local" || ref.Table != "ventas" || ref.Schema != "main" {
		t.Errorf("ref = %+v", ref)
	}
}
