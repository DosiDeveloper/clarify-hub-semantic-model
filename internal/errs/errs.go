// Package errs define los errores tipados del motor (código estable + mensaje
// amigable + detalles opcionales).
package errs

import (
	"errors"
	"fmt"
)

// Códigos de error estables del motor.
const (
	CodeModelInvalid      = "MODEL_INVALID"
	CodeInvalidConfig     = "INVALID_CONFIG"
	CodeInvalidQuery      = "INVALID_QUERY"
	CodeEntityNotFound    = "ENTITY_NOT_FOUND"
	CodeMetricNotFound    = "METRIC_NOT_FOUND"
	CodeDimensionNotFound = "DIMENSION_NOT_FOUND"
	CodeFieldNotFound     = "FIELD_NOT_FOUND"
	CodeSegmentNotFound   = "SEGMENT_NOT_FOUND"
	CodeJoinImpossible    = "JOIN_IMPOSSIBLE"
	CodeInvalidFilter     = "INVALID_FILTER"
	CodeConnectionMissing = "CONNECTION_NOT_FOUND"
	CodeConnectionExists  = "CONNECTION_EXISTS"
	CodeDBTimeout         = "DB_TIMEOUT"
	CodeDBError           = "DB_ERROR"
	CodeParseError        = "PARSE_ERROR"
	CodeInvalidRequest    = "INVALID_REQUEST"
	CodeMethodNotFound    = "METHOD_NOT_FOUND"
	CodeInternal          = "INTERNAL"
)

// Error es el error tipado del motor. Implementa error y se serializa con
// {code, message, details}.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Details != nil {
		return fmt.Sprintf("%s: %s (%v)", e.Code, e.Message, e.Details)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// New crea un error tipado.
func New(code, message string) *Error {
	return &Error{Code: code, Message: message}
}

// Newf crea un error tipado con formato.
func Newf(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// WithDetails añade detalles al error.
func (e *Error) WithDetails(details any) *Error {
	e.Details = details
	return e
}

// Wrap envuelve un error del sistema manteniendo el código del motor.
func Wrap(code, message string, cause error) *Error {
	if cause == nil {
		return &Error{Code: code, Message: message}
	}
	return &Error{Code: code, Message: fmt.Sprintf("%s: %v", message, cause)}
}

// As extrae un *Error si lo hay.
func As(err error) (*Error, bool) {
	var target *Error
	if errors.As(err, &target) {
		return target, true
	}
	return nil, false
}

// Code devuelve el código del error (o CodeInternal si no es tipado).
func Code(err error) string {
	if err == nil {
		return ""
	}
	if e, ok := As(err); ok {
		return e.Code
	}
	return CodeInternal
}
