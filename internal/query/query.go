// Package query define el AST de consulta normalizado del motor.
package query

import "encoding/json"

// Filter es una condición campo-operador-valor validada contra el catálogo.
type Filter struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value any    `json:"value,omitempty"`
}

// UnmarshalJSON tolera value ausente para operadores unarios (is_null...).
func (f *Filter) UnmarshalJSON(data []byte) error {
	type raw struct {
		Field string          `json:"field"`
		Op    string          `json:"op"`
		Value json.RawMessage `json:"value"`
	}
	var r raw
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	f.Field = r.Field
	f.Op = r.Op
	if len(r.Value) > 0 && string(r.Value) != "null" {
		var v any
		if err := json.Unmarshal(r.Value, &v); err != nil {
			return err
		}
		f.Value = v
	}
	return nil
}

// OrderBy ordena el resultado por una dimensión/métrica o un campo resoluble.
type OrderBy struct {
	Field string `json:"field"`
	Desc  bool   `json:"desc,omitempty"`
}

// Query es la entrada normalizada del motor.
type Query struct {
	Entity     string    `json:"entity"`
	Dimensions []string  `json:"dimensions,omitempty"`
	Metrics    []string  `json:"metrics,omitempty"`
	Filters    []Filter  `json:"filters,omitempty"`
	Segments   []string  `json:"segments,omitempty"`
	OrderBy    []OrderBy `json:"orderBy,omitempty"`
	Limit      int       `json:"limit,omitempty"`
	Offset     int       `json:"offset,omitempty"`
	Connection string    `json:"connection,omitempty"`
}
