package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dosideveloper/semantic-engine/pkg/engine"
)

type testMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func newTestEngine(t *testing.T) *engine.Engine {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", "..", "examples", "recipes", "models"))
	if err != nil {
		t.Fatal(err)
	}
	eng, err := engine.New(engine.Config{ModelsPath: abs, CacheTTL: -1})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	return eng
}

func request(id int, method string, params any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
}

func notify(method string, params any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
}

func runServer(t *testing.T, eng *engine.Engine, messages ...any) []testMessage {
	t.Helper()
	var in bytes.Buffer
	for _, msg := range messages {
		if err := WriteMessage(&in, msg); err != nil {
			t.Fatalf("WriteMessage: %v", err)
		}
	}
	var out bytes.Buffer
	srv := NewServer(eng, io.Discard)
	if err := srv.Serve(context.Background(), &in, &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	var msgs []testMessage
	reader := bufio.NewReader(&out)
	for {
		body, err := ReadMessage(reader)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("ReadMessage salida: %v", err)
		}
		var m testMessage
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("json salida: %v (%s)", err, body)
		}
		msgs = append(msgs, m)
	}
	return msgs
}

func responseByID(t *testing.T, msgs []testMessage, id int) testMessage {
	t.Helper()
	want := strconv.Itoa(id)
	for _, m := range msgs {
		if m.Method == "" && strings.TrimSpace(string(m.ID)) == want {
			return m
		}
	}
	t.Fatalf("no hay respuesta para id=%d", id)
	return testMessage{}
}

func lastDiagnostics(t *testing.T, msgs []testMessage, uri string) PublishDiagnosticsParams {
	t.Helper()
	var last *PublishDiagnosticsParams
	for _, m := range msgs {
		if m.Method != "textDocument/publishDiagnostics" {
			continue
		}
		var p PublishDiagnosticsParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			t.Fatalf("publishDiagnostics inválido: %v", err)
		}
		if p.URI == uri {
			copyP := p
			last = &copyP
		}
	}
	if last == nil {
		t.Fatalf("no se publicaron diagnósticos para %s", uri)
	}
	return *last
}

func completionItems(t *testing.T, msgs []testMessage, id int) []CompletionItem {
	t.Helper()
	resp := responseByID(t, msgs, id)
	if resp.Error != nil {
		t.Fatalf("completion %d devolvió error: %+v", id, resp.Error)
	}
	var list CompletionList
	if err := json.Unmarshal(resp.Result, &list); err != nil {
		t.Fatalf("CompletionList inválido: %v (%s)", err, resp.Result)
	}
	if list.Items == nil {
		t.Fatalf("items null en completion %d", id)
	}
	return list.Items
}

func hoverResult(t *testing.T, msgs []testMessage, id int) *Hover {
	t.Helper()
	resp := responseByID(t, msgs, id)
	if resp.Error != nil {
		t.Fatalf("hover %d devolvió error: %+v", id, resp.Error)
	}
	if strings.TrimSpace(string(resp.Result)) == "null" {
		return nil
	}
	var h Hover
	if err := json.Unmarshal(resp.Result, &h); err != nil {
		t.Fatalf("Hover inválido: %v (%s)", err, resp.Result)
	}
	return &h
}

func labelsOf(items []CompletionItem) map[string]CompletionItem {
	out := make(map[string]CompletionItem, len(items))
	for _, it := range items {
		out[it.Label] = it
	}
	return out
}

func TestInitializeAndTransport(t *testing.T) {
	msgs := runServer(t, nil,
		request(1, "initialize", map[string]any{}),
		request(2, "shutdown", nil),
		notify("exit", nil),
	)
	resp := responseByID(t, msgs, 1)
	if resp.Error != nil {
		t.Fatalf("initialize error: %+v", resp.Error)
	}
	var result struct {
		Capabilities map[string]any `json:"capabilities"`
		ServerInfo   map[string]any `json:"serverInfo"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	caps := result.Capabilities
	if caps["positionEncoding"] != "utf-8" || caps["hoverProvider"] != true {
		t.Errorf("capabilities inesperadas: %v", caps)
	}
	sync, _ := caps["textDocumentSync"].(map[string]any)
	if sync["openClose"] != true || sync["change"] != float64(2) {
		t.Errorf("textDocumentSync inesperado: %v", sync)
	}
	if _, ok := caps["completionProvider"].(map[string]any); !ok {
		t.Errorf("falta completionProvider: %v", caps)
	}
	if result.ServerInfo["name"] != "metrx-lsp" {
		t.Errorf("serverInfo inesperado: %v", result.ServerInfo)
	}
	shutdown := responseByID(t, msgs, 2)
	if strings.TrimSpace(string(shutdown.Result)) != "null" {
		t.Errorf("shutdown result = %s, esperaba null", shutdown.Result)
	}
}

func TestReadWriteMessageFraming(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteMessage(&buf, map[string]any{"jsonrpc": "2.0", "id": 1, "result": nil}); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(&buf)
	body, err := ReadMessage(reader)
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	if !strings.Contains(string(body), `"id":1`) {
		t.Errorf("cuerpo inesperado: %s", body)
	}
	if _, err := ReadMessage(reader); err != io.EOF {
		t.Errorf("esperaba EOF, obtuve %v", err)
	}

	lf := bufio.NewReader(strings.NewReader("Content-Type: application/vscode-jsonrpc; charset=utf-8\nContent-Length: 2\n\n{}"))
	body, err = ReadMessage(lf)
	if err != nil || string(body) != "{}" {
		t.Errorf("framing con LF y Content-Type falló: %q, %v", body, err)
	}

	bad := bufio.NewReader(strings.NewReader("Content-Length: nope\r\n\r\n{}"))
	if _, err := ReadMessage(bad); err == nil {
		t.Error("esperaba error con Content-Length inválido")
	}
}

func TestDiagnosticsParseAndSemantic(t *testing.T) {
	eng := newTestEngine(t)
	uri := "file:///query.metrx"

	parseErrText := "EVALUATE FILTER(compra, compra[total] >= )"
	fieldErrText := `EVALUATE SUMMARIZECOLUMNS(compra[nope], "Total", [gasto_total])`
	metricErrText := `EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [no_existe])`
	entityErrText := `EVALUATE FILTER(compra, inexistente[x] = 1)`
	validText := `EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total]) ORDER BY [Gasto] DESC`

	msgs := runServer(t, eng,
		request(1, "initialize", map[string]any{}),
		notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": uri, "languageId": "metrx", "version": 1, "text": parseErrText},
		}),
		notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": 2},
			"contentChanges": []map[string]any{{"text": fieldErrText}},
		}),
		notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": 3},
			"contentChanges": []map[string]any{{"text": metricErrText}},
		}),
		notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": 4},
			"contentChanges": []map[string]any{{"text": entityErrText}},
		}),
		notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": 5},
			"contentChanges": []map[string]any{{"text": validText}},
		}),
		notify("textDocument/didClose", map[string]any{
			"textDocument": map[string]any{"uri": uri},
		}),
	)

	// Recolectamos la secuencia de diagnósticos publicados.
	var published []PublishDiagnosticsParams
	for _, m := range msgs {
		if m.Method != "textDocument/publishDiagnostics" {
			continue
		}
		var p PublishDiagnosticsParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			t.Fatalf("diagnósticos inválidos: %v", err)
		}
		published = append(published, p)
	}
	if len(published) < 6 {
		t.Fatalf("esperaba al menos 6 publicaciones, hay %d", len(published))
	}

	parseDiag := published[0].Diagnostics
	if len(parseDiag) != 1 || parseDiag[0].Code != "PARSE_ERROR" || parseDiag[0].Severity != severityError || parseDiag[0].Source != "metrx" {
		t.Fatalf("diagnóstico de sintaxis inesperado: %+v", parseDiag)
	}
	if want := positionAt(parseErrText, strings.Index(parseErrText, ")")); parseDiag[0].Range.Start != want {
		t.Errorf("rango de error de sintaxis = %+v, esperaba inicio %+v", parseDiag[0].Range, want)
	}

	fieldDiag := published[1].Diagnostics
	if len(fieldDiag) != 1 || fieldDiag[0].Code != "FIELD_NOT_FOUND" || !strings.Contains(fieldDiag[0].Message, "nope") {
		t.Fatalf("diagnóstico de campo inesperado: %+v", fieldDiag)
	}
	fieldStart := strings.Index(fieldErrText, "nope")
	if want := (Range{Start: positionAt(fieldErrText, fieldStart), End: positionAt(fieldErrText, fieldStart+len("nope"))}); fieldDiag[0].Range != want {
		t.Errorf("rango de FIELD_NOT_FOUND = %+v, esperaba %+v", fieldDiag[0].Range, want)
	}

	metricDiag := published[2].Diagnostics
	if len(metricDiag) != 1 || metricDiag[0].Code != "METRIC_NOT_FOUND" {
		t.Fatalf("diagnóstico de medida inesperado: %+v", metricDiag)
	}
	metricStart := strings.Index(metricErrText, "no_existe")
	if want := (Range{Start: positionAt(metricErrText, metricStart), End: positionAt(metricErrText, metricStart+len("no_existe"))}); metricDiag[0].Range != want {
		t.Errorf("rango de METRIC_NOT_FOUND = %+v, esperaba %+v", metricDiag[0].Range, want)
	}

	entityDiag := published[3].Diagnostics
	if len(entityDiag) != 1 || entityDiag[0].Code != "ENTITY_NOT_FOUND" {
		t.Fatalf("diagnóstico de entidad inesperado: %+v", entityDiag)
	}
	entityStart := strings.Index(entityErrText, "inexistente")
	if want := (Range{Start: positionAt(entityErrText, entityStart), End: positionAt(entityErrText, entityStart+len("inexistente"))}); entityDiag[0].Range != want {
		t.Errorf("rango de ENTITY_NOT_FOUND = %+v, esperaba %+v", entityDiag[0].Range, want)
	}

	if published[4].Diagnostics == nil || len(published[4].Diagnostics) != 0 {
		t.Errorf("consulta válida con diagnósticos: %+v", published[4].Diagnostics)
	}
	if published[5].Diagnostics == nil || len(published[5].Diagnostics) != 0 {
		t.Errorf("didClose debe limpiar diagnósticos: %+v", published[5].Diagnostics)
	}
}

func TestIncrementalDidChange(t *testing.T) {
	eng := newTestEngine(t)
	uri := "file:///inc.metrx"
	initial := `EVALUATE FILTER(compra, compra[total] >= 60)`
	start := strings.Index(initial, "total")
	changeRange := map[string]any{
		"start": map[string]any{"line": 0, "character": start},
		"end":   map[string]any{"line": 0, "character": start + len("total")},
	}
	msgs := runServer(t, eng,
		request(1, "initialize", map[string]any{}),
		notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": uri, "languageId": "metrx", "version": 1, "text": initial},
		}),
		notify("textDocument/didChange", map[string]any{
			"textDocument": map[string]any{"uri": uri, "version": 2},
			"contentChanges": []map[string]any{
				{"range": changeRange, "text": "inexistente"},
			},
		}),
	)
	diags := lastDiagnostics(t, msgs, uri).Diagnostics
	if len(diags) != 1 || diags[0].Code != "FIELD_NOT_FOUND" {
		t.Fatalf("diagnóstico incremental inesperado: %+v", diags)
	}
	edited := `EVALUATE FILTER(compra, compra[inexistente] >= 60)`
	idx := strings.Index(edited, "inexistente")
	want := Range{Start: positionAt(edited, idx), End: positionAt(edited, idx+len("inexistente"))}
	if diags[0].Range != want {
		t.Errorf("rango incremental = %+v, esperaba %+v", diags[0].Range, want)
	}
}

func TestCompletionContexts(t *testing.T) {
	eng := newTestEngine(t)
	uri := "file:///completion.metrx"
	docFields := "EVALUATE SUMMARIZECOLUMNS(producto["
	docMetrics := `EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [`
	docLocal := "DEFINE MEASURE mi_medida = SUM(compra[total])\nEVALUATE SUMMARIZECOLUMNS(producto[nombre], \"M\", [mi_medida])\nORDER BY ["
	docGeneric := "EVALUATE "
	docString := `EVALUATE FILTER(compra, producto[nombre] = "Pan`
	docMetricTyped := `EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gas`
	docComment := "EVALUATE compra // gas"
	docUnknownEntity := "EVALUATE FILTER(inexistente["

	open := func(text string) map[string]any {
		return notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": uri, "languageId": "metrx", "version": 1, "text": text},
		})
	}
	change := func(version int, text string) map[string]any {
		return notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": version},
			"contentChanges": []map[string]any{{"text": text}},
		})
	}
	complete := func(id int, line, char int) map[string]any {
		return request(id, "textDocument/completion", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": line, "character": char},
		})
	}

	msgs := runServer(t, eng,
		request(1, "initialize", map[string]any{}),
		open(docFields),
		complete(2, 0, len(docFields)),
		change(2, docMetrics),
		complete(3, 0, len(docMetrics)),
		change(3, docLocal),
		complete(4, 2, len("ORDER BY [")),
		change(4, docGeneric),
		complete(5, 0, len(docGeneric)),
		change(5, docString),
		complete(6, 0, len(docString)),
		change(6, docMetricTyped),
		complete(7, 0, len(docMetricTyped)),
		change(7, docComment),
		complete(8, 0, len(docComment)),
		change(8, docUnknownEntity),
		complete(9, 0, len(docUnknownEntity)),
	)

	// 2: campos de producto dentro de producto[
	fields := labelsOf(completionItems(t, msgs, 2))
	for _, want := range []string{"id", "nombre", "categoria", "unidad", "precio"} {
		it, ok := fields[want]
		if !ok {
			t.Errorf("faltan campos de producto: %q no está en %v", want, fieldLabels(completionItems(t, msgs, 2)))
			continue
		}
		if it.Kind != kindField {
			t.Errorf("campo %q con kind %d, esperaba %d", want, it.Kind, kindField)
		}
	}
	if _, ok := fields["gasto_total"]; ok {
		t.Error("producto[ no debe sugerir medidas")
	}

	// 3: medidas dentro de [
	metrics := labelsOf(completionItems(t, msgs, 3))
	for _, want := range []string{"gasto_total", "ticket_metrx", "precio_maximo_metrx", "num_productos"} {
		if _, ok := metrics[want]; !ok {
			t.Errorf("falta medida %q en completion de [", want)
		}
	}
	if m := metrics["gasto_total"]; !strings.Contains(m.Detail, "medida SQL") || m.InsertText != "gasto_total" {
		t.Errorf("item gasto_total inesperado: %+v", m)
	}
	if m := metrics["ticket_metrx"]; !strings.Contains(m.Detail, "medida Metrx") {
		t.Errorf("item ticket_metrx inesperado: %+v", m)
	}

	// 4: medida local DEFINE y alias de salida en ORDER BY [
	locals := labelsOf(completionItems(t, msgs, 4))
	if m, ok := locals["mi_medida"]; !ok || !strings.Contains(m.Detail, "medida local") {
		t.Errorf("falta medida local mi_medida: %+v", locals["mi_medida"])
	}
	if m, ok := locals["M"]; !ok || !strings.Contains(m.Detail, "alias de salida") {
		t.Errorf("falta alias M: %+v", locals["M"])
	}

	// 5: contexto genérico
	generic := labelsOf(completionItems(t, msgs, 5))
	if e, ok := generic["compra"]; !ok || e.Kind != kindClass || !strings.Contains(e.Documentation.Value, "entidad") {
		t.Errorf("entidad compra ausente/incorrecta: %+v", generic["compra"])
	}
	if f, ok := generic["SUMMARIZECOLUMNS"]; !ok || f.Kind != kindFunction || !strings.Contains(f.Detail, "SUMMARIZECOLUMNS(") {
		t.Errorf("función SUMMARIZECOLUMNS ausente/incorrecta: %+v", generic["SUMMARIZECOLUMNS"])
	}
	if k, ok := generic["DEFINE"]; !ok || k.Kind != kindKeyword {
		t.Errorf("keyword DEFINE ausente/incorrecta: %+v", generic["DEFINE"])
	}
	if m, ok := generic["gasto_total"]; !ok || m.InsertText != "[gasto_total]" {
		t.Errorf("medida genérica gasto_total inesperada: %+v", generic["gasto_total"])
	}

	// 6 y 8: dentro de string o comentario no se sugiere nada.
	if items := completionItems(t, msgs, 6); len(items) != 0 {
		t.Errorf("completion dentro de string debería estar vacío: %+v", items)
	}
	if items := completionItems(t, msgs, 8); len(items) != 0 {
		t.Errorf("completion dentro de comentario debería estar vacío: %+v", items)
	}

	// 7: con texto ya escrito dentro de [ se siguen sugiriendo medidas.
	typed := labelsOf(completionItems(t, msgs, 7))
	if _, ok := typed["gasto_total"]; !ok {
		t.Errorf("falta gasto_total con prefijo escrito: %v", fieldLabels(completionItems(t, msgs, 7)))
	}

	// 9: entidad inexistente antes de [: no se sugieren medidas en su lugar.
	if items := completionItems(t, msgs, 9); len(items) != 0 {
		t.Errorf("entidad inexistente no debe sugerir medidas: %v", fieldLabels(items))
	}
}

func fieldLabels(items []CompletionItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Label)
	}
	return out
}

func TestHover(t *testing.T) {
	eng := newTestEngine(t)
	uri := "file:///hover.metrx"
	doc := `EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total])`
	hoverAt := func(id int, text, sub string) map[string]any {
		pos := positionAt(text, strings.Index(text, sub))
		return request(id, "textDocument/hover", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": pos.Line, "character": pos.Character},
		})
	}

	ticketDoc := `EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Ticket", [ticket_metrx])`
	localDoc := "DEFINE MEASURE mi_medida = SUM(compra[total])\nEVALUATE SUMMARIZECOLUMNS(producto[nombre], \"M\", [mi_medida])\nORDER BY [M] DESC"
	aliasPos := positionAt(localDoc, strings.Index(localDoc, "[M]")+1)

	msgs := runServer(t, eng,
		request(1, "initialize", map[string]any{}),
		notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": uri, "languageId": "metrx", "version": 1, "text": doc},
		}),
		hoverAt(2, doc, "producto"),
		hoverAt(3, doc, "nombre"),
		hoverAt(4, doc, "gasto_total"),
		hoverAt(5, doc, "SUMMARIZECOLUMNS"),
		hoverAt(6, doc, "EVALUATE"),
		request(7, "textDocument/hover", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 0, "character": len(doc)},
		}),
		notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": 2},
			"contentChanges": []map[string]any{{"text": ticketDoc}},
		}),
		hoverAt(8, ticketDoc, "ticket_metrx"),
		notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": 3},
			"contentChanges": []map[string]any{{"text": localDoc}},
		}),
		hoverAt(9, localDoc, "mi_medida"),
		request(10, "textDocument/hover", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": aliasPos.Line, "character": aliasPos.Character},
		}),
	)

	checks := []struct {
		id   int
		want []string
	}{
		{2, []string{"entidad", "Producto", "campos:"}},
		{3, []string{"columna `string`", "Nombre"}},
		{4, []string{"medida SQL", "Gasto total", "SUM(total)", "compra"}},
		{5, []string{"función", "SUMMARIZECOLUMNS("}},
		{6, []string{"palabra clave", "expresión de tabla"}},
		{8, []string{"medida Metrx", "Ticket promedio", "DIVIDE"}},
		{9, []string{"medida local", "DEFINE MEASURE"}},
		{10, []string{"alias de salida", "ORDER BY"}},
	}
	for _, c := range checks {
		h := hoverResult(t, msgs, c.id)
		if h == nil {
			t.Errorf("hover %d devolvió null", c.id)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(h.Contents.Value, w) {
				t.Errorf("hover %d sin %q:\n%s", c.id, w, h.Contents.Value)
			}
		}
	}
	if h := hoverResult(t, msgs, 7); h != nil {
		t.Errorf("hover al final del documento debería ser null: %+v", h)
	}
	if h := hoverResult(t, msgs, 2); h == nil || h.Range == nil {
		t.Error("hover de entidad debería incluir range")
	} else {
		idx := strings.Index(doc, "producto")
		want := Range{Start: positionAt(doc, idx), End: positionAt(doc, idx+len("producto"))}
		if *h.Range != want {
			t.Errorf("range de hover entidad = %+v, esperaba %+v", *h.Range, want)
		}
	}
}

func TestReloadCommandAndProtocolErrors(t *testing.T) {
	eng := newTestEngine(t)
	uri := "file:///reload.metrx"
	doc := `EVALUATE SUMMARIZECOLUMNS(producto[nombre], "Gasto", [gasto_total])`
	msgs := runServer(t, eng,
		request(1, "initialize", map[string]any{}),
		notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": uri, "languageId": "metrx", "version": 1, "text": doc},
		}),
		request(2, "workspace/executeCommand", map[string]any{"command": "metrx.reloadModel"}),
		request(3, "workspace/executeCommand", map[string]any{"command": "desconocido"}),
		request(4, "metodo/inexistente", map[string]any{}),
		request(5, "shutdown", nil),
		notify("exit", nil),
	)

	reload := responseByID(t, msgs, 2)
	if reload.Error != nil {
		t.Fatalf("reload error: %+v", reload.Error)
	}
	var res map[string]any
	if err := json.Unmarshal(reload.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res["ok"] != true || res["entities"] != float64(5) {
		t.Errorf("resultado de recarga inesperado: %v", res)
	}
	if diags := lastDiagnostics(t, msgs, uri).Diagnostics; len(diags) != 0 {
		t.Errorf("tras recargar no debería haber diagnósticos: %+v", diags)
	}
	if resp := responseByID(t, msgs, 3); resp.Error == nil || resp.Error.Code != codeInvalidParams {
		t.Errorf("comando desconocido debería dar -32602: %+v", resp)
	}
	if resp := responseByID(t, msgs, 4); resp.Error == nil || resp.Error.Code != codeMethodNotFound {
		t.Errorf("método desconocido debería dar -32601: %+v", resp)
	}
	if resp := responseByID(t, msgs, 5); strings.TrimSpace(string(resp.Result)) != "null" {
		t.Errorf("shutdown result = %s", resp.Result)
	}
}

func TestServerWithoutEngine(t *testing.T) {
	uri := "file:///solo.metrx"
	valid := "EVALUATE compra"
	invalid := "EVALUATE "
	msgs := runServer(t, nil,
		request(1, "initialize", map[string]any{}),
		notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": uri, "languageId": "metrx", "version": 1, "text": valid},
		}),
		request(2, "textDocument/completion", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 0, "character": len(valid)},
		}),
		request(3, "textDocument/hover", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 0, "character": 0},
		}),
		notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": 2},
			"contentChanges": []map[string]any{{"text": invalid}},
		}),
		request(4, "textDocument/completion", map[string]any{
			"textDocument": map[string]any{"uri": uri},
			"position":     map[string]any{"line": 0, "character": len(invalid)},
		}),
		request(5, "textDocument/completion", map[string]any{
			"textDocument": map[string]any{"uri": "file:///desconocido.metrx"},
			"position":     map[string]any{"line": 0, "character": 0},
		}),
		request(6, "workspace/executeCommand", map[string]any{"command": "metrx.reloadModel"}),
		request(7, "shutdown", nil),
		notify("exit", nil),
	)

	// Sin modelo: solo sintaxis.
	var published []PublishDiagnosticsParams
	for _, m := range msgs {
		if m.Method != "textDocument/publishDiagnostics" || m.Method == "" {
			continue
		}
		var p PublishDiagnosticsParams
		_ = json.Unmarshal(m.Params, &p)
		published = append(published, p)
	}
	if len(published) < 3 {
		t.Fatalf("esperaba 3 publicaciones, hay %d", len(published))
	}
	if published[0].Diagnostics == nil || len(published[0].Diagnostics) != 0 {
		t.Errorf("sin modelo, consulta válida no debe tener diagnósticos: %+v", published[0].Diagnostics)
	}
	if len(published[1].Diagnostics) != 1 || published[1].Diagnostics[0].Code != "PARSE_ERROR" {
		t.Errorf("sin modelo, consulta inválida debe dar PARSE_ERROR: %+v", published[1].Diagnostics)
	}

	generic := labelsOf(completionItems(t, msgs, 2))
	if _, ok := generic["SUMMARIZECOLUMNS"]; !ok {
		t.Error("sin modelo debe sugerir funciones")
	}
	if _, ok := generic["compra"]; ok {
		t.Error("sin modelo no debe sugerir entidades")
	}
	h := hoverResult(t, msgs, 3)
	if h == nil || !strings.Contains(h.Contents.Value, "palabra clave") {
		t.Errorf("hover de EVALUATE sin modelo inesperado: %+v", h)
	}
	empty := completionItems(t, msgs, 4)
	if len(empty) != 0 {
		// En contexto genérico sin modelo sí hay funciones y keywords; solo
		// comprobamos que no revienta.
		if _, ok := labelsOf(empty)["SUM"]; !ok {
			t.Errorf("completion genérico sin modelo raro: %v", fieldLabels(empty))
		}
	}
	if unknown := completionItems(t, msgs, 5); len(unknown) != 0 {
		t.Errorf("completion de documento desconocido debe estar vacío: %+v", unknown)
	}
	reload := responseByID(t, msgs, 6)
	var res map[string]any
	if err := json.Unmarshal(reload.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res["ok"] != false || res["error"] == "" {
		t.Errorf("recarga sin modelo inesperada: %v", res)
	}
}

// TestReloadOnTmdlSaveAndWatchedFiles comprueba que guardar un .tmdl o recibir
// workspace/didChangeWatchedFiles recarga el catálogo y recalcula diagnósticos.
func TestReloadOnTmdlSaveAndWatchedFiles(t *testing.T) {
	src, err := filepath.Abs(filepath.Join("..", "..", "examples", "recipes", "models"))
	if err != nil {
		t.Fatal(err)
	}
	models := filepath.Join(t.TempDir(), "models")
	copyTree(t, src, models)

	eng, err := engine.New(engine.Config{ModelsPath: models, CacheTTL: -1})
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })

	tablePath := filepath.Join(models, "tables", "producto.tmdl")
	tableURI := "file:///" + filepath.ToSlash(tablePath)
	uri := "file:///reload_auto.metrx"
	doc1 := `EVALUATE SUMMARIZECOLUMNS(producto[prueba_lsp], "Gasto", [gasto_total])`
	doc2 := `EVALUATE SUMMARIZECOLUMNS(producto[otro_lsp], "Gasto", [gasto_total])`

	// Primer disparo: añadimos prueba_lsp al archivo y guardamos (.tmdl).
	appendColumn(t, tablePath, "prueba_lsp")
	msgs := runServer(t, eng,
		request(1, "initialize", map[string]any{}),
		notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": uri, "languageId": "metrx", "version": 1, "text": doc1},
		}),
		notify("textDocument/didSave", map[string]any{
			"textDocument": map[string]any{"uri": tableURI},
		}),
	)
	published := allDiagnostics(t, msgs, uri)
	if len(published) != 2 {
		t.Fatalf("esperaba 2 publicaciones de %s, hay %d", uri, len(published))
	}
	if len(published[0]) != 1 || published[0][0].Code != "FIELD_NOT_FOUND" {
		t.Fatalf("antes de recargar debería faltar prueba_lsp: %+v", published[0])
	}
	if len(published[1]) != 0 {
		t.Fatalf("tras didSave del .tmdl debería validar prueba_lsp: %+v", published[1])
	}

	// Segundo disparo: añadimos otro_lsp y notificamos el cambio de archivo.
	appendColumn(t, tablePath, "otro_lsp")
	msgs = runServer(t, eng,
		request(1, "initialize", map[string]any{}),
		notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": uri, "languageId": "metrx", "version": 1, "text": doc2},
		}),
		notify("workspace/didChangeWatchedFiles", map[string]any{
			"changes": []map[string]any{{"uri": tableURI, "type": 1}},
		}),
	)
	published = allDiagnostics(t, msgs, uri)
	if len(published) != 2 {
		t.Fatalf("esperaba 2 publicaciones de %s, hay %d", uri, len(published))
	}
	if len(published[0]) != 1 || published[0][0].Code != "FIELD_NOT_FOUND" {
		t.Fatalf("antes de recargar debería faltar otro_lsp: %+v", published[0])
	}
	if len(published[1]) != 0 {
		t.Fatalf("tras didChangeWatchedFiles debería validar otro_lsp: %+v", published[1])
	}
}

func allDiagnostics(t *testing.T, msgs []testMessage, uri string) [][]Diagnostic {
	t.Helper()
	var out [][]Diagnostic
	for _, m := range msgs {
		if m.Method != "textDocument/publishDiagnostics" {
			continue
		}
		var p PublishDiagnosticsParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			t.Fatalf("publishDiagnostics inválido: %v", err)
		}
		if p.URI == uri {
			out = append(out, p.Diagnostics)
		}
	}
	return out
}

func appendColumn(t *testing.T, path, name string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	addition := "\n\tcolumn " + name + "\n\t\tdataType: string\n\t\tlabel: " + name + "\n"
	if err := os.WriteFile(path, append(data, addition...), 0o644); err != nil {
		t.Fatal(err)
	}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatalf("copiando modelo: %v", err)
	}
}

func TestPositionOffsetRoundTrip(t *testing.T) {
	text := "abc\r\ndef\nghi"
	for off := 0; off <= len(text); off++ {
		pos := positionAt(text, off)
		if got := offsetAt(text, pos); got != off {
			t.Fatalf("offset %d -> %+v -> %d", off, pos, got)
		}
	}
	if got := offsetAt(text, Position{Line: 99, Character: 0}); got != len(text) {
		t.Errorf("línea fuera de rango = %d, esperaba %d", got, len(text))
	}
	if got := offsetAt(text, Position{Line: 0, Character: 999}); got != 4 {
		t.Errorf("carácter fuera de línea = %d, esperaba 4", got)
	}
	if got := positionAt(text, len(text)); got.Line != 2 || got.Character != 3 {
		t.Errorf("posición final = %+v", got)
	}
	edited := applyChanges("hello world", []TextDocumentContentChangeEvent{
		{Range: &Range{Start: Position{0, 0}, End: Position{0, 5}}, Text: "bye"},
		{Range: &Range{Start: Position{0, 3}, End: Position{0, 3}}, Text: "!"},
	})
	if edited != "bye! world" {
		t.Errorf("applyChanges = %q, esperaba %q", edited, "bye! world")
	}
}
