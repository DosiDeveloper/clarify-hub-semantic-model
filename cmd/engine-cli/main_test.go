package main

import (
	"fmt"
	"testing"
)

func TestParseFilter(t *testing.T) {
	f, err := parseFilter("fecha>=2026-01-01")
	if err != nil {
		t.Fatal(err)
	}
	if f.Field != "fecha" || f.Op != ">=" || f.Value != "2026-01-01" {
		t.Errorf("filtro = %+v", f)
	}

	f, err = parseFilter("total = 10.5")
	if err != nil {
		t.Fatal(err)
	}
	if f.Field != "total" || f.Op != "=" || f.Value != "10.5" {
		t.Errorf("filtro = %+v", f)
	}

	f, err = parseFilter("producto.nombre contains pan")
	if err != nil {
		t.Fatal(err)
	}
	if f.Field != "producto.nombre" || f.Op != "contains" || f.Value != "pan" {
		t.Errorf("filtro = %+v", f)
	}

	f, err = parseFilter("id in 1, 2, 3")
	if err != nil {
		t.Fatal(err)
	}
	if f.Op != "in" {
		t.Errorf("op = %s", f.Op)
	}
	vals, ok := f.Value.([]any)
	if !ok || len(vals) != 3 || fmt.Sprint(vals[2]) != "3" {
		t.Errorf("valores in = %#v", f.Value)
	}

	f, err = parseFilter("fecha is_null")
	if err != nil {
		t.Fatal(err)
	}
	if f.Op != "is_null" || f.Value != nil {
		t.Errorf("is_null = %+v", f)
	}

	f, err = parseFilter(`nombre = 'Pan dulce'`)
	if err != nil {
		t.Fatal(err)
	}
	if f.Value != "Pan dulce" {
		t.Errorf("valor entrecomillado = %#v", f.Value)
	}

	for _, bad := range []string{"", "sinoperador", "=10", "campo = "} {
		if _, err := parseFilter(bad); err == nil {
			t.Errorf("parseFilter(%q) debería fallar", bad)
		}
	}
}

func TestParseOrder(t *testing.T) {
	cases := []struct {
		in   string
		expr string
		desc bool
	}{
		{"gasto_total", "gasto_total", false},
		{"gasto_total:desc", "gasto_total", true},
		{"gasto_total:asc", "gasto_total", false},
		{"producto desc", "producto", true},
		{"fecha:month desc", "fecha:month", true},
	}
	for _, tc := range cases {
		ob, err := parseOrder(tc.in)
		if err != nil {
			t.Fatalf("parseOrder(%q): %v", tc.in, err)
		}
		if ob.Field != tc.expr || ob.Desc != tc.desc {
			t.Errorf("parseOrder(%q) = %+v, want %s desc=%v", tc.in, ob, tc.expr, tc.desc)
		}
	}
	if _, err := parseOrder("  "); err == nil {
		t.Error("orden vacío debería fallar")
	}
}
