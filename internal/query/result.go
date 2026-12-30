package query

// Result es el resultado de ejecutar una consulta.
//
// Se incluyen elapsed_ms (contrato de la UI) y durationMs (nombre de la
// arquitectura) con el mismo valor para no romper a ningún consumidor.
type Result struct {
	Columns    []string `json:"columns"`
	Rows       [][]any  `json:"rows"`
	SQL        string   `json:"sql,omitempty"`
	Language   string   `json:"language,omitempty"`
	Cached     bool     `json:"cached"`
	ElapsedMS  int64    `json:"elapsed_ms"`
	DurationMS int64    `json:"durationMs"`
}

// Clone devuelve una copia profunda del resultado (filas y columnas).
func (r *Result) Clone() *Result {
	if r == nil {
		return nil
	}
	clone := *r
	clone.Columns = append([]string(nil), r.Columns...)
	if clone.Columns == nil {
		clone.Columns = []string{}
	}
	clone.Rows = make([][]any, len(r.Rows))
	for i, row := range r.Rows {
		clone.Rows[i] = append([]any(nil), row...)
		if clone.Rows[i] == nil {
			clone.Rows[i] = []any{}
		}
	}
	if clone.Rows == nil {
		clone.Rows = [][]any{}
	}
	return &clone
}
