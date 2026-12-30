package catalog

import (
	"strings"
	"testing"

	"github.com/dosideveloper/semantic-engine/internal/errs"
)

func buildMetrxModel(t *testing.T, metrics string) (*Catalog, error) {
	t.Helper()
	content := `
connection local
	type: duckdb
	path: ":memory:"

table venta
	source: local.main.ventas
	column id
		dataType: int
	column monto
		dataType: double
	column cantidad
		dataType: double
` + metrics
	files := []SourceFile{{Name: "model.tmdl", Content: content}}
	return Build(BuildOptions{Files: files})
}

func TestBuildMetrxMetricsViewLanguageAndDependencies(t *testing.T) {
	cat, err := buildMetrxModel(t, `
	measure suma_metrx = SUM(venta[monto])
		language: metrx
		label: Suma Metrx
	measure doble_metrx = [suma_metrx] * 2
		language: metrx
	measure suma_sql = SUM(monto)
`)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	view := cat.View()
	if len(view.Entities) != 1 {
		t.Fatalf("entities = %d", len(view.Entities))
	}
	byName := map[string]MetricView{}
	for _, m := range view.Entities[0].Metrics {
		byName[m.Name] = m
	}
	if m := byName["suma_metrx"]; m.Language != "metrx" || m.Formula != "SUM(venta[monto])" {
		t.Errorf("suma_metrx = %+v", m)
	}
	if m := byName["doble_metrx"]; m.Language != "metrx" || m.Formula != "[suma_metrx] * 2" {
		t.Errorf("doble_metrx = %+v", m)
	}
	if m := byName["suma_sql"]; m.Language != "sql" || m.Formula != "SUM(monto)" {
		t.Errorf("suma_sql = %+v", m)
	}
	// Search también encuentra métricas de Metrx.
	res := cat.Search("doble_metrx")
	if len(res.Entities) != 1 || len(res.Entities[0].Metrics) != 1 || res.Entities[0].Metrics[0].Name != "doble_metrx" {
		t.Errorf("Search(doble_metrx) = %+v", res)
	}
}

func TestBuildMetrxValidationErrors(t *testing.T) {
	cases := []struct {
		name    string
		metrics string
		want    string
	}{
		{
			name: "lenguaje inválido",
			metrics: `
	measure m = SUM(monto)
		language: pascal`,
			want: "inválido",
		},
		{
			name: "Metrx inválida",
			metrics: `
	measure m = SUM(venta[monto]
		language: metrx`,
			want: "Metrx inválida",
		},
		{
			name: "columna inexistente",
			metrics: `
	measure m = SUM(venta[no_existe])
		language: metrx`,
			want: "referencia a campo inexistente",
		},
		{
			name: "entidad inexistente",
			metrics: `
	measure m = SUM(fantasma[monto])
		language: metrx`,
			want: "referencia a entidad inexistente",
		},
		{
			name: "medida inexistente",
			metrics: `
	measure m = [no_existe] * 2
		language: metrx`,
			want: "referencia a medida inexistente",
		},
		{
			name: "ciclo entre medidas de Metrx",
			metrics: `
	measure a = [b] + 1
		language: metrx
	measure b = [a] + 1
		language: metrx`,
			want: "dependencias circulares",
		},
		{
			name: "ciclo mixto SQL/Metrx",
			metrics: `
	measure a = [b] + 1
		language: metrx
	measure b = a + 1`,
			want: "dependencias circulares",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := buildMetrxModel(t, tc.metrics)
			if err == nil {
				t.Fatalf("esperaba error de validación")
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

func TestExampleModelHasMetrxMetrics(t *testing.T) {
	cat, err := LoadDir(exampleModels, "")
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	for _, name := range []string{"ticket_metrx", "unidades_por_compra_metrx", "gasto_pan_metrx"} {
		res := cat.Search(name)
		found := false
		for _, ent := range res.Entities {
			for _, m := range ent.Metrics {
				if m.Name == name && m.Language == "metrx" {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("métrica de Metrx de ejemplo %q no encontrada en el catálogo", name)
		}
	}
}
