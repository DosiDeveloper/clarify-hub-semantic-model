package rpc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dosideveloper/semantic-engine/internal/catalog"
	"github.com/dosideveloper/semantic-engine/internal/errs"
	"github.com/dosideveloper/semantic-engine/internal/rpc"
	"github.com/dosideveloper/semantic-engine/pkg/engine"
)

func newTestServer(t *testing.T) (*rpc.Server, *engine.Engine) {
	t.Helper()
	csvAbs, _ := filepath.Abs("../../examples/recipes/data")
	dbPath := filepath.ToSlash(filepath.Join(t.TempDir(), "recipes.duckdb"))
	dir := filepath.Join(t.TempDir(), "models")
	src := "../../examples/recipes/models"
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		content := string(data)
		content = strings.ReplaceAll(content, `path: "../data/recipes.duckdb"`, fmt.Sprintf(`path: "%s"`, dbPath))
		content = strings.ReplaceAll(content, `csvDir: "../data"`, fmt.Sprintf(`csvDir: "%s"`, filepath.ToSlash(csvAbs)))
		return os.WriteFile(target, []byte(content), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(engine.Config{ModelsPath: dir, CacheTTL: time.Minute})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	return rpc.NewServer(eng), eng
}

type rpcResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Details any    `json:"details"`
	} `json:"error"`
}

func call(t *testing.T, s *rpc.Server, line string) rpcResp {
	t.Helper()
	out := s.HandleLine(context.Background(), []byte(line))
	if len(out) == 0 {
		t.Fatal("respuesta vacía")
	}
	var resp rpcResp
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("respuesta JSON inválida: %v (%s)", err, out)
	}
	return resp
}

func TestCatalogMethods(t *testing.T) {
	s, _ := newTestServer(t)
	ctx := context.Background()

	resp := call(t, s, `{"jsonrpc":"2.0","id":1,"method":"catalog.list"}`)
	if resp.Error != nil {
		t.Fatalf("error: %+v", resp.Error)
	}
	if string(resp.ID) != "1" || resp.JSONRPC != "2.0" {
		t.Errorf("id/jsonrpc = %s/%s", resp.ID, resp.JSONRPC)
	}
	var view catalog.CatalogView
	if err := json.Unmarshal(resp.Result, &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Entities) != 5 {
		t.Fatalf("entities = %d", len(view.Entities))
	}

	// catalog.search con {query}
	resp = call(t, s, `{"jsonrpc":"2.0","id":2,"method":"catalog.search","params":{"query":"gasto_total"}}`)
	if resp.Error != nil {
		t.Fatal(resp.Error)
	}
	var search catalog.CatalogView
	if err := json.Unmarshal(resp.Result, &search); err != nil {
		t.Fatal(err)
	}
	if len(search.Entities) != 1 || search.Entities[0].Name != "compra" {
		t.Errorf("search = %+v", search)
	}

	// catalog.search con {q}
	resp = call(t, s, `{"jsonrpc":"2.0","id":3,"method":"catalog.search","params":{"q":"receta"}}`)
	if err := json.Unmarshal(resp.Result, &search); err != nil {
		t.Fatal(err)
	}
	if len(search.Entities) == 0 {
		t.Error("catalog.search con q no devolvió resultados")
	}

	// Search vacío devuelve todo
	resp = call(t, s, `{"jsonrpc":"2.0","id":4,"method":"catalog.search","params":{"query":""}}`)
	if err := json.Unmarshal(resp.Result, &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Entities) != 5 {
		t.Errorf("search vacío = %d entidades", len(view.Entities))
	}
	_ = ctx
}

func TestQueryRunDirectWrappedAndCache(t *testing.T) {
	s, _ := newTestServer(t)
	line := `{"jsonrpc":"2.0","id":10,"method":"query.run","params":{"entity":"compra","metrics":["gasto_total"],"dimensions":["producto"],"filters":[{"field":"fecha","op":">=","value":"2026-01-01"}],"orderBy":[{"field":"gasto_total","desc":true}]}}`
	resp := call(t, s, line)
	if resp.Error != nil {
		t.Fatalf("error: %+v", resp.Error)
	}
	// Verificar claves JSON esperadas por el frontend (elapsed_ms) y arquitectura (durationMs, cached)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(resp.Result, &raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"columns", "rows", "sql", "cached", "elapsed_ms", "durationMs"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("falta clave %q en result: %s", key, resp.Result)
		}
	}
	var res engine.Result
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.Cached {
		t.Error("primera consulta no debe estar cacheada")
	}
	if len(res.Rows) != 5 || res.Columns[0] != "producto" || res.Columns[1] != "gasto_total" {
		t.Errorf("resultado inesperado: %+v", res)
	}

	// Segunda idéntica -> cached true
	resp = call(t, s, line)
	if err := json.Unmarshal(resp.Result, &res); err != nil {
		t.Fatal(err)
	}
	if !res.Cached {
		t.Error("segunda consulta idéntica debe venir de caché")
	}

	// Forma envuelta {"query": {...}}
	wrapped := `{"jsonrpc":"2.0","id":11,"method":"query.run","params":{"query":{"entity":"compra","metrics":["num_compras"]}}}`
	resp = call(t, s, wrapped)
	if resp.Error != nil {
		t.Fatalf("wrapped error: %+v", resp.Error)
	}
	var res2 engine.Result
	if err := json.Unmarshal(resp.Result, &res2); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(res2.Rows[0][0]) != "10" {
		t.Errorf("num_compras = %#v", res2.Rows)
	}

	// query.run sin params -> error
	resp = call(t, s, `{"jsonrpc":"2.0","id":12,"method":"query.run"}`)
	if resp.Error == nil {
		t.Fatal("esperaba error sin params")
	}
	if resp.Error.Code == 0 || resp.Error.Message == "" {
		t.Errorf("error mal formado: %+v", resp.Error)
	}

	// query.run con métrica inexistente -> error tipado
	resp = call(t, s, `{"jsonrpc":"2.0","id":13,"method":"query.run","params":{"entity":"compra","metrics":["nope"]}}`)
	if resp.Error == nil {
		t.Fatal("esperaba error")
	}
	if resp.Error.Code != -32000 {
		t.Errorf("code = %d", resp.Error.Code)
	}
	details, _ := resp.Error.Details.(map[string]any)
	if details["code"] != errs.CodeMetricNotFound {
		t.Errorf("details.code = %v (%s)", details["code"], resp.Error.Details)
	}
}

func TestModelReloadRPC(t *testing.T) {
	s, _ := newTestServer(t)

	// TMDL inválido
	bad := `{"jsonrpc":"2.0","id":1,"method":"model.reload","params":{"tmdl":"entidades: ["}}`
	resp := call(t, s, bad)
	if resp.Error != nil {
		t.Fatalf("model.reload inválido no debe ser error RPC: %+v", resp.Error)
	}
	var rr engine.ReloadResult
	if err := json.Unmarshal(resp.Result, &rr); err != nil {
		t.Fatal(err)
	}
	if rr.OK {
		t.Fatal("esperaba ok=false")
	}
	if rr.Error == "" {
		t.Error("falta mensaje de error")
	}
	// El catálogo sigue disponible
	resp = call(t, s, `{"jsonrpc":"2.0","id":2,"method":"catalog.list"}`)
	var view catalog.CatalogView
	_ = json.Unmarshal(resp.Result, &view)
	if len(view.Entities) != 5 {
		t.Errorf("catálogo previo perdido: %d", len(view.Entities))
	}

	// model.reload sin params -> recarga desde disco (éxito)
	resp = call(t, s, `{"jsonrpc":"2.0","id":3,"method":"model.reload"}`)
	if err := json.Unmarshal(resp.Result, &rr); err != nil {
		t.Fatal(err)
	}
	if !rr.OK || rr.Entities != 5 {
		t.Errorf("reload desde disco: %+v", rr)
	}
}

func TestConnectionsAndDialects(t *testing.T) {
	s, _ := newTestServer(t)

	resp := call(t, s, `{"jsonrpc":"2.0","id":1,"method":"connections.list"}`)
	if resp.Error != nil {
		t.Fatal(resp.Error)
	}
	var list struct {
		Connections []engine.ConnectionInfo `json:"connections"`
	}
	if err := json.Unmarshal(resp.Result, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Connections) != 1 || list.Connections[0].ID != "local" || list.Connections[0].Kind != "duckdb" || list.Connections[0].Status != "ok" {
		t.Errorf("connections = %+v", list.Connections)
	}

	resp = call(t, s, `{"jsonrpc":"2.0","id":2,"method":"connections.test","params":{"id":"local"}}`)
	if resp.Error != nil {
		t.Fatalf("connections.test local: %+v", resp.Error)
	}
	if !strings.Contains(string(resp.Result), `"ok":true`) {
		t.Errorf("result = %s", resp.Result)
	}

	// también acepta {name}
	resp = call(t, s, `{"jsonrpc":"2.0","id":3,"method":"connections.test","params":{"name":"local"}}`)
	if resp.Error != nil {
		t.Fatalf("connections.test name: %+v", resp.Error)
	}

	resp = call(t, s, `{"jsonrpc":"2.0","id":4,"method":"connections.test","params":{"id":"nope"}}`)
	if resp.Error == nil {
		t.Fatal("conexión desconocida debe dar error")
	}
	details, _ := resp.Error.Details.(map[string]any)
	if details["code"] != errs.CodeConnectionMissing {
		t.Errorf("details = %v", resp.Error.Details)
	}

	// sin id/name
	resp = call(t, s, `{"jsonrpc":"2.0","id":5,"method":"connections.test","params":{}}`)
	if resp.Error == nil {
		t.Error("connections.test sin id debe fallar")
	}

	// connections.create (extensión local)
	resp = call(t, s, `{"jsonrpc":"2.0","id":6,"method":"connections.create","params":{"name":"otra","kind":"duckdb"}}`)
	if resp.Error != nil {
		t.Fatalf("connections.create: %+v", resp.Error)
	}
	var info engine.ConnectionInfo
	if err := json.Unmarshal(resp.Result, &info); err != nil {
		t.Fatal(err)
	}
	if info.ID != "otra" || info.Kind != "duckdb" {
		t.Errorf("created = %+v", info)
	}
	resp = call(t, s, `{"jsonrpc":"2.0","id":7,"method":"connections.create","params":{"name":"otra","kind":"duckdb"}}`)
	if resp.Error == nil {
		t.Error("duplicado debe fallar")
	}
	details, _ = resp.Error.Details.(map[string]any)
	if details["code"] != errs.CodeConnectionExists {
		t.Errorf("details = %v", resp.Error.Details)
	}

	resp = call(t, s, `{"jsonrpc":"2.0","id":8,"method":"dialects.list"}`)
	var dl struct {
		Dialects []string `json:"dialects"`
	}
	if err := json.Unmarshal(resp.Result, &dl); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(dl.Dialects, ",")
	for _, want := range []string{"duckdb", "postgres", "mysql"} {
		if !strings.Contains(joined, want) {
			t.Errorf("falta dialecto %s en %v", want, dl.Dialects)
		}
	}
}

func TestProtocolErrorsNotificationsAndBatch(t *testing.T) {
	s, _ := newTestServer(t)

	// método desconocido
	resp := call(t, s, `{"jsonrpc":"2.0","id":1,"method":"no.existe","params":{}}`)
	if resp.Error == nil || resp.Error.Code != -32601 {
		t.Errorf("method not found: %+v", resp.Error)
	}

	// JSON inválido
	resp = call(t, s, `{esto no es json`)
	if resp.Error == nil || resp.Error.Code != -32700 {
		t.Errorf("parse error: %+v", resp.Error)
	}
	if string(resp.ID) != "null" {
		t.Errorf("id en parse error = %s", resp.ID)
	}

	// falta method
	resp = call(t, s, `{"jsonrpc":"2.0","id":2}`)
	if resp.Error == nil || resp.Error.Code != -32600 {
		t.Errorf("invalid request: %+v", resp.Error)
	}

	// notificación (sin id): no responder
	if out := s.HandleLine(context.Background(), []byte(`{"jsonrpc":"2.0","method":"catalog.list"}`)); out != nil {
		t.Errorf("notificación no debe responderse: %s", out)
	}

	// lote con una petición y una notificación
	batch := `[{"jsonrpc":"2.0","id":10,"method":"dialects.list"},{"jsonrpc":"2.0","method":"catalog.list"}]`
	out := s.HandleLine(context.Background(), []byte(batch))
	var responses []rpcResp
	if err := json.Unmarshal(out, &responses); err != nil {
		t.Fatalf("batch inválido: %v (%s)", err, out)
	}
	if len(responses) != 1 || string(responses[0].ID) != "10" {
		t.Errorf("batch responses = %+v", responses)
	}

	// lote vacío
	resp = call(t, s, `[]`)
	if resp.Error == nil || resp.Error.Code != -32600 {
		t.Errorf("batch vacío: %+v", resp.Error)
	}

	// id string preservado
	resp = call(t, s, `{"jsonrpc":"2.0","id":"abc","method":"dialects.list"}`)
	if string(resp.ID) != `"abc"` {
		t.Errorf("id string = %s", resp.ID)
	}
}

func TestServeNDJSON(t *testing.T) {
	s, _ := newTestServer(t)
	input := strings.Join([]string{
		``,
		`{"jsonrpc":"2.0","id":1,"method":"catalog.list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"dialects.list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"query.run","params":{"entity":"compra","metrics":["num_compras"]}}`, // sin \n final
	}, "\n")
	var out bytes.Buffer
	var logBuf bytes.Buffer
	if err := s.Serve(context.Background(), strings.NewReader(input), &out, &logBuf); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("esperaba 3 respuestas, got %d:\n%s", len(lines), out.String())
	}
	for i, line := range lines {
		var resp rpcResp
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("línea %d inválida: %v", i, err)
		}
		if resp.Error != nil {
			t.Fatalf("línea %d con error: %+v", i, resp.Error)
		}
		if string(resp.ID) != fmt.Sprint(i+1) {
			t.Errorf("línea %d id = %s", i, resp.ID)
		}
	}
}
