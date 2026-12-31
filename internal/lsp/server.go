package lsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/dosideveloper/semantic-engine/pkg/engine"
)

type document struct {
	text    string
	version int
}

// Server atiende un cliente LSP por stdio (o cualquier io.Reader/io.Writer).
// No es seguro para uso concurrente: Serve procesa los mensajes en orden.
type Server struct {
	eng  *engine.Engine
	log  io.Writer
	docs map[string]*document
}

// NewServer crea un servidor LSP. eng puede ser nil para trabajar solo con
// diagnósticos de sintaxis y autocompletado/hover de palabras clave y funciones.
func NewServer(eng *engine.Engine, log io.Writer) *Server {
	if log == nil {
		log = io.Discard
	}
	return &Server{eng: eng, log: log, docs: map[string]*document{}}
}

// Serve procesa mensajes LSP hasta shutdown+exit, EOF o error de transporte.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	reader := bufio.NewReader(in)
	for {
		body, err := ReadMessage(reader)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		var msg incoming
		if err := json.Unmarshal(body, &msg); err != nil {
			if werr := WriteMessage(out, errorResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: codeParseError, Message: "JSON inválido: " + err.Error()},
			}); werr != nil {
				return werr
			}
			continue
		}
		if msg.Method == "" {
			// Respuesta del cliente a una petición del servidor (no enviamos).
			continue
		}
		isRequest := len(msg.ID) > 0 && !bytes.Equal(bytes.TrimSpace(msg.ID), []byte("null"))
		result, rpcErr, exit := s.handle(ctx, msg.Method, msg.Params, out)
		if isRequest {
			var resp any
			if rpcErr != nil {
				resp = errorResponse{JSONRPC: "2.0", ID: msg.ID, Error: rpcErr}
			} else {
				resp = successResponse{JSONRPC: "2.0", ID: msg.ID, Result: result}
			}
			if err := WriteMessage(out, resp); err != nil {
				return err
			}
		}
		if exit {
			return nil
		}
	}
}

func (s *Server) handle(ctx context.Context, method string, params json.RawMessage, out io.Writer) (any, *rpcError, bool) {
	switch method {
	case "initialize":
		return s.initializeResult(), nil, false
	case "initialized", "$/cancelRequest", "$/setTrace", "workspace/didChangeConfiguration":
		return nil, nil, false
	case "shutdown":
		return nil, nil, false
	case "exit":
		return nil, nil, true

	case "textDocument/didOpen":
		var p DidOpenTextDocumentParams
		if err := decodeParams(params, &p); err != nil {
			return nil, err, false
		}
		uri := p.TextDocument.URI
		s.docs[uri] = &document{text: p.TextDocument.Text, version: p.TextDocument.Version}
		s.publish(ctx, uri, out)
		return nil, nil, false

	case "textDocument/didChange":
		var p DidChangeTextDocumentParams
		if err := decodeParams(params, &p); err != nil {
			return nil, err, false
		}
		uri := p.TextDocument.URI
		doc := s.docs[uri]
		if doc == nil {
			return nil, nil, false
		}
		doc.text = applyChanges(doc.text, p.ContentChanges)
		doc.version = p.TextDocument.Version
		s.publish(ctx, uri, out)
		return nil, nil, false

	case "textDocument/didClose":
		var p DidCloseTextDocumentParams
		if err := decodeParams(params, &p); err != nil {
			return nil, err, false
		}
		uri := p.TextDocument.URI
		delete(s.docs, uri)
		s.writeDiagnostics(uri, []Diagnostic{}, out)
		return nil, nil, false

	case "textDocument/didSave":
		var p DidSaveTextDocumentParams
		if err := decodeParams(params, &p); err != nil {
			return nil, err, false
		}
		uri := p.TextDocument.URI
		if p.Text != nil {
			if doc := s.docs[uri]; doc != nil {
				doc.text = *p.Text
			}
		}
		if strings.HasSuffix(strings.ToLower(uri), ".tmdl") {
			s.reloadModel()
			s.publishAll(ctx, out)
			return nil, nil, false
		}
		if doc := s.docs[uri]; doc != nil {
			s.publish(ctx, uri, out)
		}
		return nil, nil, false

	case "textDocument/completion":
		var p TextDocumentPositionParams
		if err := decodeParams(params, &p); err != nil {
			return nil, err, false
		}
		doc := s.docs[p.TextDocument.URI]
		if doc == nil {
			return CompletionList{Items: []CompletionItem{}}, nil, false
		}
		offset := offsetAt(doc.text, p.Position)
		return CompletionList{IsIncomplete: false, Items: s.completionItems(doc.text, offset)}, nil, false

	case "textDocument/hover":
		var p TextDocumentPositionParams
		if err := decodeParams(params, &p); err != nil {
			return nil, err, false
		}
		doc := s.docs[p.TextDocument.URI]
		if doc == nil {
			return nil, nil, false
		}
		return s.hover(doc.text, offsetAt(doc.text, p.Position)), nil, false

	case "workspace/didChangeWatchedFiles":
		s.reloadModel()
		s.publishAll(ctx, out)
		return nil, nil, false

	case "workspace/executeCommand":
		var p ExecuteCommandParams
		if err := decodeParams(params, &p); err != nil {
			return nil, err, false
		}
		if p.Command != commandReload {
			return nil, &rpcError{Code: codeInvalidParams, Message: "comando desconocido: " + p.Command}, false
		}
		res := s.reloadModel()
		s.publishAll(ctx, out)
		return res, nil, false

	default:
		return nil, &rpcError{Code: codeMethodNotFound, Message: "método no soportado: " + method}, false
	}
}

func decodeParams(params json.RawMessage, v any) *rpcError {
	if len(params) == 0 || string(params) == "null" {
		return nil
	}
	if err := json.Unmarshal(params, v); err != nil {
		return &rpcError{Code: codeInvalidParams, Message: "parámetros inválidos: " + err.Error()}
	}
	return nil
}

func (s *Server) initializeResult() map[string]any {
	return map[string]any{
		"capabilities": map[string]any{
			"positionEncoding": "utf-8",
			"textDocumentSync": map[string]any{
				"openClose": true,
				"change":    syncIncremental,
				"save":      map[string]any{"includeText": false},
			},
			"completionProvider": map[string]any{
				"resolveProvider":   false,
				"triggerCharacters": []string{"[", "'", "."},
			},
			"hoverProvider": true,
			"executeCommandProvider": map[string]any{
				"commands": []string{commandReload},
			},
		},
		"serverInfo": map[string]any{
			"name":    "metrx-lsp",
			"version": "0.1.0",
		},
	}
}

func (s *Server) logf(format string, args ...any) {
	if s.log == nil {
		return
	}
	fmt.Fprintf(s.log, "[metrx-lsp] "+format+"\n", args...)
}

func (s *Server) publish(ctx context.Context, uri string, out io.Writer) {
	doc := s.docs[uri]
	if doc == nil {
		return
	}
	s.writeDiagnostics(uri, s.validate(ctx, doc.text), out)
}

func (s *Server) publishAll(ctx context.Context, out io.Writer) {
	uris := make([]string, 0, len(s.docs))
	for uri := range s.docs {
		uris = append(uris, uri)
	}
	sort.Strings(uris)
	for _, uri := range uris {
		s.publish(ctx, uri, out)
	}
}

func (s *Server) writeDiagnostics(uri string, diags []Diagnostic, out io.Writer) {
	if diags == nil {
		diags = []Diagnostic{}
	}
	err := WriteMessage(out, notification{
		JSONRPC: "2.0",
		Method:  "textDocument/publishDiagnostics",
		Params: PublishDiagnosticsParams{
			URI:         uri,
			Diagnostics: diags,
		},
	})
	if err != nil {
		s.logf("no se pudieron enviar diagnósticos de %s: %v", uri, err)
	}
}

func (s *Server) reloadModel() map[string]any {
	if s.eng == nil {
		msg := "sin modelo cargado; inicia metrx-lsp con --models <ruta> o CLARIFY_MODELS"
		s.logf("%s", msg)
		return map[string]any{"ok": false, "error": msg}
	}
	res := s.eng.Reload()
	if !res.OK {
		s.logf("recarga fallida: %s", res.Error)
		return map[string]any{"ok": false, "error": res.Error, "errors": res.Errors}
	}
	s.logf("modelo recargado: %d entidades", res.Entities)
	return map[string]any{"ok": true, "entities": res.Entities}
}
