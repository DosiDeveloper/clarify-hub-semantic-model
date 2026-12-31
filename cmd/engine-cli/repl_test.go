package main

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dosideveloper/semantic-engine/pkg/engine"
)

func setupReplExampleModel(t *testing.T) string {
	t.Helper()
	repoData, err := filepath.Abs(filepath.Join("..", "..", "examples", "recipes", "data"))
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.ToSlash(filepath.Join(t.TempDir(), "recipes.duckdb"))
	transform := func(content string) string {
		content = strings.ReplaceAll(content, `path: "../data/recipes.duckdb"`, fmt.Sprintf(`path: "%s"`, dbPath))
		content = strings.ReplaceAll(content, `csvDir: "../data"`, fmt.Sprintf(`csvDir: "%s"`, filepath.ToSlash(repoData)))
		return content
	}
	src := filepath.Join("..", "..", "examples", "recipes", "models")
	dst := filepath.Join(t.TempDir(), "models")
	err = filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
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
		return os.WriteFile(target, []byte(transform(string(data))), 0o644)
	})
	if err != nil {
		t.Fatalf("copiar modelo de ejemplo: %v", err)
	}
	return dst
}

func runTestRepl(t *testing.T, models, connections, script string) (string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	r := newRepl(models, connections, strings.NewReader(script), &out, &errOut, false)
	if err := r.Run(context.Background()); err != nil {
		t.Fatalf("repl.Run: %v", err)
	}
	return out.String(), errOut.String()
}

func TestReplMetrxAndCommands(t *testing.T) {
	models := setupReplExampleModel(t)
	script := strings.Join([]string{
		`:gen compra | gasto_total, ticket_metrx`,
		`EVALUATE FILTER(compra, compra[total] >= 60)`,
		`:sql EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total])`,
		`EVALUATE SUMMARIZECOLUMNS(`,
		`  producto[nombre],`,
		`  "Gasto", [gasto_total]`,
		`) ORDER BY [Gasto] DESC`,
		`consulta invalida`,
		`:gen producto | precio_promedio, precio_maximo_metrx`,
		`:run`,
		`:help`,
		`:quit`,
		`esto_no_debe_ejecutarse`,
	}, "\n") + "\n"

	out, errOut := runTestRepl(t, models, "", script)

	for _, want := range []string{
		"Modelo cargado:",
		"Consulta Metrx generada:",
		`producto[nombre]`,
		`"gasto_total", [gasto_total]`,
		`"ticket_metrx", [ticket_metrx]`,
		"Pan",
		"170.5",
		"3 filas",
		"SELECT",
		"Gasto",
		"precio_maximo_metrx",
		"Comandos:",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("salida sin %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errOut, "PARSE_ERROR") {
		t.Errorf("errores sin PARSE_ERROR:\n%s", errOut)
	}
	// :quit debe detener el REPL antes de la última consulta.
	if strings.Contains(errOut, "esto_no_debe_ejecutarse") {
		t.Errorf(":quit no detuvo el REPL:\n%s", errOut)
	}
}

func TestReplLoadTMDLWithSourcesAndHotReload(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	modelDir := filepath.Join(root, "model")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	csv := "id,monto\n1,10.5\n2,20\n3,5.5\n"
	if err := os.WriteFile(filepath.Join(dataDir, "ventas.csv"), []byte(csv), 0o644); err != nil {
		t.Fatal(err)
	}
	modelTMDL := `model demo

table ventas
	source: local.main.ventas
	column id
		dataType: int64
	column monto
		dataType: double
	measure total = SUM(monto)
`
	if err := os.WriteFile(filepath.Join(modelDir, "model.tmdl"), []byte(modelTMDL), 0o644); err != nil {
		t.Fatal(err)
	}
	connectionsTMDL := `connection local
	type: sqlite
	path: ":memory:"
	csvDir: "../data"
`
	if err := os.WriteFile(filepath.Join(modelDir, "connections.tmdl"), []byte(connectionsTMDL), 0o644); err != nil {
		t.Fatal(err)
	}
	modelFile := filepath.Join(modelDir, "model.tmdl")
	updated := `model demo

table ventas
	source: local.main.ventas
	column id
		dataType: int64
	column monto
		dataType: double
	measure total = SUM(monto)
	measure doble = SUM(monto) * 2
`
	updatedFile := filepath.Join(root, "updated.tmdl")
	if err := os.WriteFile(updatedFile, []byte(updated), 0o644); err != nil {
		t.Fatal(err)
	}

	script := strings.Join([]string{
		":load " + quoteArg(modelFile),
		":test local",
		`EVALUATE SUMMARIZECOLUMNS("Total", [total])`,
		":load " + quoteArg(filepath.Join(root, "no-existe.tmdl")),
		`EVALUATE SUMMARIZECOLUMNS("Total", [total])`,
		":tmdl " + quoteArg(updatedFile),
		`EVALUATE SUMMARIZECOLUMNS("Doble", [doble])`,
		":quit",
	}, "\n") + "\n"

	out, errOut := runTestRepl(t, "", "", script)
	for _, want := range []string{
		"Modelo cargado:",
		"entidades: ventas",
		"conexión local: ok",
		"Total",
		"36",
		"Doble",
		"72",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("salida sin %q:\n%s\nstderr:\n%s", want, out, errOut)
		}
	}
	if !strings.Contains(errOut, "no se pudo leer el modelo") && !strings.Contains(errOut, "no existe") && !strings.Contains(errOut, "INVALID_CONFIG") && !strings.Contains(errOut, "MODEL_INVALID") {
		t.Errorf("se esperaba error al cargar una ruta inexistente:\n%s", errOut)
	}
}

func TestReplDefaultExampleMetrics(t *testing.T) {
	models := setupReplExampleModel(t)
	script := ":gen compra\n:gen producto\n:sql\n:quit\n"
	out, errOut := runTestRepl(t, models, "", script)
	if errOut != "" {
		t.Fatalf("stderr inesperado:\n%s", errOut)
	}
	for _, want := range []string{
		`producto[nombre]`,
		`"gasto_pan_metrx", [gasto_pan_metrx]`,
		`"precio_maximo_metrx", [precio_maximo_metrx]`,
		"SELECT",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("salida sin %q:\n%s", want, out)
		}
	}
}

func TestGenerateMetrx(t *testing.T) {
	models := setupReplExampleModel(t)
	eng, err := engine.New(engine.Config{ModelsPath: models})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	cat := eng.Catalog()

	cases := []struct {
		spec string
		want []string
	}{
		{
			spec: "compra",
			want: []string{
				"EVALUATE SUMMARIZECOLUMNS(",
				"  producto[nombre],",
				`  "gasto_total", [gasto_total],`,
				`  "ticket_metrx", [ticket_metrx]`,
				"ORDER BY [gasto_total] DESC",
			},
		},
		{
			spec: "compra producto.categoria producto | ticket_metrx, [gasto_total]",
			want: []string{
				"  producto[categoria],",
				"  producto[nombre],",
				`  "ticket_metrx", [ticket_metrx],`,
				`  "gasto_total", [gasto_total]`,
				"ORDER BY [ticket_metrx] DESC",
			},
		},
		{
			spec: "producto",
			want: []string{
				"  producto[nombre],",
				`  "num_productos", [num_productos],`,
				`  "precio_promedio", [precio_promedio],`,
				`  "precio_maximo_metrx", [precio_maximo_metrx]`,
			},
		},
		{
			spec: "receta categoria |",
			want: []string{
				"  receta[categoria]",
				"ORDER BY [categoria]",
			},
		},
	}
	for _, tc := range cases {
		got, err := generateMetrx(cat, tc.spec)
		if err != nil {
			t.Fatalf("generateMetrx(%q): %v", tc.spec, err)
		}
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("generateMetrx(%q) sin %q:\n%s", tc.spec, w, got)
			}
		}
	}

	for _, bad := range []string{"", "desconocida", "compra | desconocida", "compra producto[nope]", "compra | nope"} {
		if _, err := generateMetrx(cat, bad); err == nil {
			t.Errorf("generateMetrx(%q) debería fallar", bad)
		}
	}
}

func TestMetrxIncomplete(t *testing.T) {
	cases := []struct {
		src  string
		want bool
	}{
		{`EVALUATE compra`, false},
		{`EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total]`, true},
		{`EVALUATE FILTER(compra, producto[nombre] = "Pan (grande")`, false},
		{`EVALUATE FILTER(compra, compra[total] >= 60) // (`, false},
		{`EVALUATE FILTER(compra, compra[total] >= 60) /*`, true},
		{"EVALUATE FILTER(compra, producto[nombre] = \"Pan\")\n", false},
	}
	for _, tc := range cases {
		if got := metrxIncomplete(tc.src); got != tc.want {
			t.Errorf("metrxIncomplete(%q) = %v, esperaba %v", tc.src, got, tc.want)
		}
	}
}

func quoteArg(s string) string {
	return `"` + s + `"`
}
