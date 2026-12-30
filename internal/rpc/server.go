// Package rpc implementa el protocolo JSON-RPC 2.0 del motor: framing NDJSON
// (una petición/respuesta por línea) sobre stdin/stdout o cualquier io.Reader/
// io.Writer.
package rpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/dosideveloper/semantic-engine/internal/errs"
	"github.com/dosideveloper/semantic-engine/internal/query"
	"github.com/dosideveloper/semantic-engine/pkg/engine"
)

// Códigos JSON-RPC estándar.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
	codeAppError       = -32000
)

// Server expone un Engine por JSON-RPC.
type Server struct {
	eng *engine.Engine
}

// NewServer crea un servidor JSON-RPC para el motor.
func NewServer(eng *engine.Engine) *Server {
	return &Server{eng: eng}
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	// campos JSON-RPC 1.0/legacy tolerados
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

// Serve procesa mensajes NDJSON hasta EOF o error de lectura.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer, log io.Writer) error {
	reader := bufio.NewReader(in)
	writer := bufio.NewWriter(out)
	for {
		line, err := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			if resp := s.HandleLine(ctx, line); len(resp) > 0 {
				if _, werr := writer.Write(resp); werr != nil {
					return werr
				}
				if werr := writer.WriteByte('\n'); werr != nil {
					return werr
				}
				if werr := writer.Flush(); werr != nil {
					return werr
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// HandleLine procesa una línea cruda y devuelve la respuesta JSON (sin \n),
// o nil si era una notificación.
func (s *Server) HandleLine(ctx context.Context, line []byte) []byte {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			return mustMarshal(errorResponse(nil, codeParseError, "JSON inválido: "+err.Error(), nil))
		}
		if len(batch) == 0 {
			return mustMarshal(errorResponse(nil, codeInvalidRequest, "lote JSON-RPC vacío", nil))
		}
		var responses []response
		for _, raw := range batch {
			if r := s.handleMessage(ctx, raw); r != nil {
				responses = append(responses, *r)
			}
		}
		if len(responses) == 0 {
			return nil
		}
		return mustMarshal(responses)
	}
	if resp := s.handleMessage(ctx, trimmed); resp != nil {
		return mustMarshal(resp)
	}
	return nil
}

func (s *Server) handleMessage(ctx context.Context, raw []byte) *response {
	var req request
	if err := json.Unmarshal(raw, &req); err != nil {
		return errorResponse(nil, codeParseError, "JSON inválido: "+err.Error(), nil)
	}
	if req.Method == "" {
		return errorResponse(req.ID, codeInvalidRequest, "falta el campo method", nil)
	}
	isNotification := len(req.ID) == 0
	result, err := s.Dispatch(ctx, req.Method, req.Params)
	if isNotification {
		return nil
	}
	if err != nil {
		return errorFromErr(req.ID, err)
	}
	return &response{JSONRPC: "2.0", ID: normalizeID(req.ID), Result: result}
}

// Dispatch ejecuta un método JSON-RPC y devuelve su resultado.
func (s *Server) Dispatch(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if len(bytes.TrimSpace(params)) == 0 {
		params = json.RawMessage("null")
	}
	switch method {
	case "catalog.list":
		return s.eng.Catalog().View(), nil
	case "catalog.search":
		var p struct {
			Query string `json:"query"`
			Q     string `json:"q"`
		}
		if err := unmarshalParams(params, &p); err != nil {
			return nil, err
		}
		q := p.Query
		if strings.TrimSpace(q) == "" {
			q = p.Q
		}
		return s.eng.Catalog().Search(q), nil
	case "query.run":
		q, err := parseQueryParams(params)
		if err != nil {
			return nil, err
		}
		return s.eng.Query(ctx, q)
	case "query.metrx":
		var p struct {
			Query            string `json:"query"`
			Metrx string `json:"metrx"`
		}
		if err := unmarshalParams(params, &p); err != nil {
			return nil, err
		}
		text := p.Query
		if strings.TrimSpace(text) == "" {
			text = p.Metrx
		}
		if strings.TrimSpace(text) == "" {
			return nil, errs.New(errs.CodeInvalidRequest, "query.metrx necesita {query} o {metrx} con el texto de la Metrx")
		}
		return s.eng.QueryMetrx(ctx, text)
	case "model.reload":
		var p struct {
			TMDL string `json:"tmdl"`
		}
		if err := unmarshalOptionalParams(params, &p); err != nil {
			return nil, err
		}
		if strings.TrimSpace(p.TMDL) != "" {
			return s.eng.ReloadTMDL(p.TMDL), nil
		}
		return s.eng.Reload(), nil
	case "connections.list":
		return map[string]any{"connections": s.eng.Connections(ctx)}, nil
	case "connections.test":
		var p struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := unmarshalParams(params, &p); err != nil {
			return nil, err
		}
		name := p.ID
		if strings.TrimSpace(name) == "" {
			name = p.Name
		}
		if strings.TrimSpace(name) == "" {
			return nil, errs.New(errs.CodeInvalidRequest, "connections.test necesita {id} o {name}")
		}
		if err := s.eng.TestConnection(ctx, name); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	case "connections.create":
		var in engine.CreateConnectionInput
		if err := unmarshalParams(params, &in); err != nil {
			return nil, err
		}
		return s.eng.CreateConnection(ctx, in)
	case "dialects.list":
		return map[string]any{"dialects": s.eng.Dialects()}, nil
	default:
		return nil, errs.Newf(errs.CodeMethodNotFound, "método no soportado: %s", method)
	}
}

func parseQueryParams(params json.RawMessage) (query.Query, error) {
	var q query.Query
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return q, errs.New(errs.CodeInvalidRequest, "query.run necesita parámetros de consulta")
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &probe); err != nil {
		return q, errs.New(errs.CodeInvalidRequest, "parámetros de query.run inválidos: "+err.Error())
	}
	if wrapped, ok := probe["query"]; ok && len(wrapped) > 0 {
		if err := json.Unmarshal(wrapped, &q); err != nil {
			return q, errs.New(errs.CodeInvalidRequest, "parámetros de query.run inválidos: "+err.Error())
		}
		return q, nil
	}
	if err := json.Unmarshal(trimmed, &q); err != nil {
		return q, errs.New(errs.CodeInvalidRequest, "parámetros de query.run inválidos: "+err.Error())
	}
	return q, nil
}

func unmarshalParams(params json.RawMessage, target any) error {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return errs.New(errs.CodeInvalidRequest, "faltan parámetros")
	}
	if err := json.Unmarshal(trimmed, target); err != nil {
		return errs.New(errs.CodeInvalidRequest, "parámetros inválidos: "+err.Error())
	}
	return nil
}

func unmarshalOptionalParams(params json.RawMessage, target any) error {
	trimmed := bytes.TrimSpace(params)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if err := json.Unmarshal(trimmed, target); err != nil {
		return errs.New(errs.CodeInvalidRequest, "parámetros inválidos: "+err.Error())
	}
	return nil
}

func normalizeID(id json.RawMessage) json.RawMessage {
	if len(bytes.TrimSpace(id)) == 0 {
		return json.RawMessage("null")
	}
	return id
}

func errorResponse(id json.RawMessage, code int, message string, details any) *response {
	return &response{
		JSONRPC: "2.0",
		ID:      normalizeID(id),
		Error:   &rpcError{Code: code, Message: message, Details: details},
	}
}

func errorFromErr(id json.RawMessage, err error) *response {
	if e, ok := errs.As(err); ok {
		code := codeAppError
		switch e.Code {
		case errs.CodeMethodNotFound:
			code = codeMethodNotFound
		case errs.CodeInvalidRequest, errs.CodeInvalidQuery, errs.CodeInvalidConfig, errs.CodeParseError:
			code = codeInvalidParams
		case errs.CodeInternal:
			code = codeInternalError
		}
		details := map[string]any{"code": e.Code}
		if e.Details != nil {
			details["details"] = e.Details
		}
		return errorResponse(id, code, e.Message, details)
	}
	return errorResponse(id, codeInternalError, fmt.Sprintf("error interno: %v", err), nil)
}

func mustMarshal(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		return []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"error serializando respuesta"}}`)
	}
	return data
}
