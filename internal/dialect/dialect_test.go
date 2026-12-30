package dialect

import "testing"

func TestQuoteIdent(t *testing.T) {
	if got := Quote(`a"b`); got != `"a""b"` {
		t.Errorf("Quote = %s", got)
	}
	my, _ := For("mysql")
	if got := my.QuoteIdent("col"); got != "`col`" {
		t.Errorf("mysql QuoteIdent = %s", got)
	}
}

func TestForAndPlaces(t *testing.T) {
	pg, err := For("postgres")
	if err != nil {
		t.Fatal(err)
	}
	if pg.Placeholder(1) != "$1" || pg.Placeholder(3) != "$3" {
		t.Errorf("postgres placeholders = %s, %s", pg.Placeholder(1), pg.Placeholder(3))
	}
	for _, name := range []string{"duckdb", "postgres", "mysql", "sqlite"} {
		d, err := For(name)
		if err != nil {
			t.Fatalf("For(%s): %v", name, err)
		}
		if d.Name() == "" {
			t.Errorf("dialecto %s sin nombre", name)
		}
		if d.Cast("x", "int") == "" || d.DateTrunc("month", "x") == "" {
			t.Errorf("dialecto %s devolvió expresión vacía", name)
		}
	}
	if _, err := For("oracle"); err == nil {
		t.Error("For(oracle) debería fallar")
	}
}

func TestLimitOffset(t *testing.T) {
	cases := []struct {
		kind       string
		limit, off int
		want       string
	}{
		{"duckdb", 10, 0, "LIMIT 10"},
		{"duckdb", 10, 5, "LIMIT 10 OFFSET 5"},
		{"duckdb", 0, 5, "OFFSET 5"},
		{"postgres", 10, 5, "LIMIT 10 OFFSET 5"},
		{"mysql", 10, 5, "LIMIT 10 OFFSET 5"},
		{"mysql", 0, 5, "LIMIT 18446744073709551615 OFFSET 5"},
		{"sqlite", 0, 5, "LIMIT -1 OFFSET 5"},
		{"sqlite", 0, 0, ""},
	}
	for _, tc := range cases {
		d, _ := For(tc.kind)
		if got := d.LimitOffset(tc.limit, tc.off); got != tc.want {
			t.Errorf("%s.LimitOffset(%d,%d) = %q, want %q", tc.kind, tc.limit, tc.off, got, tc.want)
		}
	}
}

func TestNormalizeUnit(t *testing.T) {
	cases := map[string]string{
		"mes": "month", "month": "month", "año": "year", "ano": "year",
		"dia": "day", "día": "day", "semana": "week", "trimestre": "quarter",
	}
	for in, want := range cases {
		got, ok := NormalizeUnit(in)
		if !ok || got != want {
			t.Errorf("NormalizeUnit(%q) = %q,%v want %q", in, got, ok, want)
		}
	}
	if _, ok := NormalizeUnit("siglo"); ok {
		t.Error("siglo no debería ser unidad válida")
	}
}
