package executor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/dosideveloper/semantic-engine/internal/errs"
	"github.com/dosideveloper/semantic-engine/internal/model"
)

func TestManagerExecuteWithCSVSeed(t *testing.T) {
	csvDir, err := filepath.Abs("../../examples/recipes/data")
	if err != nil {
		t.Fatal(err)
	}
	conns := map[string]model.Connection{
		"local": {Tipo: "duckdb", Path: ":memory:", CSVDir: csvDir},
	}
	m := NewManager(conns, nil)
	defer m.Close()
	ctx := context.Background()

	cols, rows, err := m.Execute(ctx, "local", "SELECT COUNT(*) AS n FROM compras", nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(cols) != 1 || cols[0] != "n" || len(rows) != 1 {
		t.Fatalf("cols=%v rows=%v", cols, rows)
	}
	if got := toInt64(t, rows[0][0]); got != 10 {
		t.Errorf("compras = %d, esperaba 10", got)
	}

	cols, rows, err = m.Execute(ctx, "local", "SELECT nombre, categoria, precio FROM productos ORDER BY id LIMIT 1", nil)
	if err != nil {
		t.Fatalf("Execute productos: %v", err)
	}
	if len(cols) != 3 {
		t.Fatalf("cols = %v", cols)
	}
	if rows[0][0] != "Pan" || rows[0][1] != "Panadería" {
		t.Errorf("fila = %#v", rows[0])
	}
	if f, ok := rows[0][2].(float64); !ok || f != 2.5 {
		t.Errorf("precio = %#v (%T)", rows[0][2], rows[0][2])
	}

	// Parámetros
	_, rows, err = m.Execute(ctx, "local", "SELECT COUNT(*) FROM compras WHERE fecha >= ?", []any{"2026-02-01"})
	if err != nil {
		t.Fatalf("Execute parametrizado: %v", err)
	}
	if got := toInt64(t, rows[0][0]); got != 4 {
		t.Errorf("compras desde 2026-02-01 = %d, esperaba 4", got)
	}

	// NULL handling
	_, rows, err = m.Execute(ctx, "local", "SELECT NULL AS vacio", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rows[0][0] != nil {
		t.Errorf("NULL = %#v", rows[0][0])
	}
}

func toInt64(t *testing.T, v any) int64 {
	t.Helper()
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	default:
		t.Fatalf("no es entero: %#v (%T)", v, v)
		return 0
	}
}

func TestManagerErrors(t *testing.T) {
	m := NewManager(map[string]model.Connection{
		"local": {Tipo: "sqlite", Path: ":memory:"},
	}, nil)
	defer m.Close()
	ctx := context.Background()

	_, _, err := m.Execute(ctx, "nope", "SELECT 1", nil)
	var e *errs.Error
	if !errors.As(err, &e) || e.Code != errs.CodeConnectionMissing {
		t.Fatalf("esperaba CONNECTION_NOT_FOUND, got %v", err)
	}

	_, _, err = m.Execute(ctx, "local", "SELECT * FROM tabla_que_no_existe", nil)
	if !errors.As(err, &e) || e.Code != errs.CodeDBError {
		t.Fatalf("esperaba DB_ERROR, got %v", err)
	}

	_, _, err = m.Execute(ctx, "local", "SELECT ?", []any{1})
	if err != nil {
		t.Fatalf("consulta trivial: %v", err)
	}
}

func TestEffectiveDialect(t *testing.T) {
	m := NewManager(map[string]model.Connection{
		"local":  {Tipo: "duckdb", Path: ":memory:"},
		"sqlite": {Tipo: "sqlite", Path: ":memory:"},
		"pg":     {Tipo: "postgres", Host: "localhost", DBName: "x", User: "u"},
		"my":     {Tipo: "mysql", Host: "localhost", DBName: "x", User: "u"},
	}, nil)
	cases := map[string]string{
		"local":  "sqlite", // fallback local sin CGO
		"sqlite": "sqlite",
		"pg":     "postgres",
		"my":     "mysql",
	}
	for name, want := range cases {
		d, err := m.EffectiveDialect(name)
		if err != nil {
			t.Fatalf("EffectiveDialect(%s): %v", name, err)
		}
		if d.Name() != want {
			t.Errorf("EffectiveDialect(%s) = %s, want %s", name, d.Name(), want)
		}
	}
	if _, err := m.EffectiveDialect("nope"); err == nil {
		t.Error("conexión inexistente debería fallar")
	}
}

func TestSeedDirectorySkipsExistingAndSanitizes(t *testing.T) {
	dir := t.TempDir()
	csv := "id,nombre completo\n1,Ana María\n2,Luis\n"
	if err := os.WriteFile(filepath.Join(dir, "Personas Test.csv"), []byte(csv), 0o644); err != nil {
		t.Fatal(err)
	}
	conns := map[string]model.Connection{"local": {Tipo: "sqlite", Path: ":memory:", CSVDir: dir}}
	m := NewManager(conns, nil)
	defer m.Close()
	ctx := context.Background()
	_, rows, err := m.Execute(ctx, "local", `SELECT COUNT(*) FROM "personas_test"`, nil)
	if err != nil {
		t.Fatalf("tabla sanitizada no encontrada: %v", err)
	}
	if got := toInt64(t, rows[0][0]); got != 2 {
		t.Errorf("filas = %d", got)
	}
	_, rows, err = m.Execute(ctx, "local", `SELECT "nombre_completo" FROM personas_test ORDER BY id`, nil)
	if err != nil {
		t.Fatalf("columna sanitizada: %v", err)
	}
	if rows[0][0] != "Ana María" {
		t.Errorf("valor = %#v", rows[0][0])
	}
}

func TestSanitizeIdent(t *testing.T) {
	cases := map[string]string{
		"Recetas":         "recetas",
		"nombre completo": "nombre_completo",
		"a-b.c":           "a_b_c",
		"123abc":          "t_123abc",
		"  ":              "",
	}
	for in, want := range cases {
		if got := sanitizeIdent(in); got != want {
			t.Errorf("sanitizeIdent(%q) = %q, want %q", in, got, want)
		}
	}
}
