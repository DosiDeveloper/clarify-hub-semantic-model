// Package lsp implementa un Language Server Protocol (LSP) mínimo para el
// lenguaje de consultas Metrx: diagnóstico de sintaxis/semántica contra el
// catálogo del motor, autocompletado y hover.
package lsp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ReadMessage lee un mensaje LSP con framing de cabeceras Content-Length.
// Devuelve io.EOF cuando la entrada termina limpiamente entre mensajes.
func ReadMessage(r *bufio.Reader) ([]byte, error) {
	contentLength := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			if len(line) == 0 {
				return nil, err
			}
			if !errors.Is(err, io.EOF) {
				return nil, err
			}
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if contentLength >= 0 {
				break
			}
			if err != nil {
				return nil, io.EOF
			}
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(key), "Content-Length") {
			n, convErr := strconv.Atoi(strings.TrimSpace(value))
			if convErr != nil || n < 0 {
				return nil, fmt.Errorf("Content-Length inválido: %q", value)
			}
			contentLength = n
		}
		if err != nil {
			return nil, io.ErrUnexpectedEOF
		}
	}
	body := make([]byte, contentLength)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

// WriteMessage escribe un mensaje LSP con framing Content-Length.
func WriteMessage(w io.Writer, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "Content-Length: %d\r\n\r\n", len(body))
	buf.Write(body)
	_, err = w.Write(buf.Bytes())
	return err
}
