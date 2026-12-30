package rpc_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dosideveloper/semantic-engine/pkg/engine"
)

func TestQueryMetrxRPC(t *testing.T) {
	s, _ := newTestServer(t)

	line := `{"jsonrpc":"2.0","id":20,"method":"query.metrx","params":{"query":"EVALUATE SUMMARIZECOLUMNS(producto[nombre], \"Gasto\", [gasto_total]) ORDER BY [Gasto] DESC"}}`
	resp := call(t, s, line)
	if resp.Error != nil {
		t.Fatalf("error: %+v", resp.Error)
	}
	var res engine.Result
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		t.Fatalf("resultado inválido: %v (%s)", err, resp.Result)
	}
	if res.Language != "metrx" || res.SQL == "" {
		t.Errorf("resultado = %+v", res)
	}
	if got := strings.Join(res.Columns, ","); got != "nombre,Gasto" {
		t.Errorf("columns = %s", got)
	}
	if len(res.Rows) != 5 || res.Rows[0][0] != "Pan" {
		t.Errorf("rows = %#v", res.Rows)
	}
	if res.Cached {
		t.Error("no debería estar cacheada en la primera llamada")
	}

	// Segunda idéntica -> cached true.
	resp = call(t, s, line)
	var cached engine.Result
	if err := json.Unmarshal(resp.Result, &cached); err != nil {
		t.Fatal(err)
	}
	if !cached.Cached {
		t.Error("la segunda llamada debería venir de caché")
	}

	// Alias {metrx}.
	resp = call(t, s, `{"jsonrpc":"2.0","id":21,"method":"query.metrx","params":{"metrx":"EVALUATE SUMMARIZECOLUMNS(\"Total\", [gasto_total])"}}`)
	if resp.Error != nil {
		t.Fatalf("alias metrx error: %+v", resp.Error)
	}
	var total engine.Result
	if err := json.Unmarshal(resp.Result, &total); err != nil {
		t.Fatal(err)
	}
	if len(total.Rows) != 1 || len(total.Columns) != 1 || total.Columns[0] != "Total" {
		t.Errorf("resultado alias = %+v", total)
	}
}

func TestQueryMetrxRPCErrors(t *testing.T) {
	s, _ := newTestServer(t)

	// Error de sintaxis: -32602 con línea/columna en details.details.
	resp := call(t, s, `{"jsonrpc":"2.0","id":30,"method":"query.metrx","params":{"query":"EVALUATE FILTER(\n  compra,\n  compra[total] >\n)"}}`)
	if resp.Error == nil {
		t.Fatal("esperaba error de parseo")
	}
	if resp.Error.Code != -32602 {
		t.Errorf("code = %d, esperaba -32602", resp.Error.Code)
	}
	if !strings.Contains(resp.Error.Message, "Metrx") {
		t.Errorf("message = %q", resp.Error.Message)
	}
	details, ok := resp.Error.Details.(map[string]any)
	if !ok {
		t.Fatalf("details = %#v", resp.Error.Details)
	}
	if details["code"] != "PARSE_ERROR" {
		t.Errorf("details.code = %#v", details["code"])
	}
	inner, ok := details["details"].(map[string]any)
	if !ok {
		t.Fatalf("details.details = %#v", details["details"])
	}
	if inner["line"] != float64(4) || inner["column"] != float64(1) {
		t.Errorf("posición = %v:%v", inner["line"], inner["column"])
	}

	// Parámetros vacíos.
	resp = call(t, s, `{"jsonrpc":"2.0","id":31,"method":"query.metrx","params":{}}`)
	if resp.Error == nil || resp.Error.Code != -32602 {
		t.Fatalf("respuesta = %+v", resp)
	}

	// Error de compilación (medida inexistente) con details.code.
	resp = call(t, s, `{"jsonrpc":"2.0","id":32,"method":"query.metrx","params":{"query":"EVALUATE SUMMARIZECOLUMNS(producto[nombre], \"X\", [no_existe])"}}`)
	if resp.Error == nil {
		t.Fatal("esperaba error de métrica inexistente")
	}
	details, _ = resp.Error.Details.(map[string]any)
	if details["code"] != "METRIC_NOT_FOUND" {
		t.Errorf("details = %#v", resp.Error.Details)
	}
}
