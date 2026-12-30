// Package model define las estructuras del modelo semántico (TMDL) del motor:
// entidades, campos, relaciones, métricas, segmentos y conexiones.
package model

import (
	"fmt"
	"strings"
)

// Tipos de campo soportados por el modelo.
const (
	TypeString = "string"
	TypeInt    = "int"
	TypeFloat  = "float"
	TypeDate   = "date"
	TypeBool   = "bool"
)

// Tipos de relación soportados.
const (
	RelManyToOne  = "muchos_a_uno"
	RelOneToMany  = "uno_a_muchos"
	RelOneToOne   = "uno_a_uno"
	RelManyToMany = "muchos_a_muchos"
)

// Field es una columna lógica de una entidad.
type Field struct {
	Nombre      string `json:"name"`
	Tipo        string `json:"type"`
	Etiqueta    string `json:"label,omitempty"`
	Descripcion string `json:"description,omitempty"`
}

// Relation une una entidad con otra mediante una condición SQL.
type Relation struct {
	Entidad string `json:"entity"`
	Tipo    string `json:"type"`
	On      string `json:"on"`
}

// Metric es una medida agregada expresada como fórmula SQL (`formula`) o como
// Metrx (`metrx`). Ambas son excluyentes.
type Metric struct {
	Nombre       string   `json:"name"`
	Etiqueta     string   `json:"label,omitempty"`
	Formula      string   `json:"formula,omitempty"`
	Metrx        string   `json:"metrx,omitempty"`
	Descripcion  string   `json:"description,omitempty"`
	Formato      string   `json:"format,omitempty"`
	Dependencias []string `json:"dependencies,omitempty"`
}

// IsMetrx indica si la métrica está definida como Metrx.
func (m Metric) IsMetrx() bool { return strings.TrimSpace(m.Metrx) != "" }

// Language devuelve "metrx" o "sql" según la definición de la métrica.
func (m Metric) Language() string {
	if m.IsMetrx() {
		return "metrx"
	}
	return "sql"
}

// Expression devuelve el texto visible de la métrica (Metrx o SQL).
func (m Metric) Expression() string {
	if m.IsMetrx() {
		return m.Metrx
	}
	return m.Formula
}

// Segment es una cláusula predefinida que filtra filas de la entidad.
type Segment struct {
	Nombre      string `json:"name"`
	Etiqueta    string `json:"label,omitempty"`
	Condicion   string `json:"condition"`
	Descripcion string `json:"description,omitempty"`
}

// Entity es una tabla lógica del negocio.
type Entity struct {
	Nombre      string     `json:"name"`
	Etiqueta    string     `json:"label,omitempty"`
	Descripcion string     `json:"description,omitempty"`
	Fuente      string     `json:"source"`
	Campos      []Field    `json:"fields,omitempty"`
	Relaciones  []Relation `json:"relations,omitempty"`
	Metricas    []Metric   `json:"metrics,omitempty"`
	Segmentos   []Segment  `json:"segments,omitempty"`
}

// Connection describe cómo conectarse a una base de datos.
type Connection struct {
	Tipo        string `json:"kind"`
	Path        string `json:"path,omitempty"`
	Host        string `json:"host,omitempty"`
	Port        int    `json:"port,omitempty"`
	DBName      string `json:"dbname,omitempty"`
	User        string `json:"user,omitempty"`
	PasswordEnv string `json:"passwordEnv,omitempty"`
	SSLMode     string `json:"sslMode,omitempty"`
	CSVDir      string `json:"csvDir,omitempty"`
	Seed        bool   `json:"seed,omitempty"`
}

// Field busca un campo por nombre.
func (e *Entity) Field(name string) (Field, bool) {
	for _, f := range e.Campos {
		if f.Nombre == name {
			return f, true
		}
	}
	return Field{}, false
}

// Metric busca una métrica por nombre.
func (e *Entity) Metric(name string) (Metric, bool) {
	for _, m := range e.Metricas {
		if m.Nombre == name {
			return m, true
		}
	}
	return Metric{}, false
}

// Segment busca un segmento por nombre.
func (e *Entity) Segment(name string) (Segment, bool) {
	for _, s := range e.Segmentos {
		if s.Nombre == name {
			return s, true
		}
	}
	return Segment{}, false
}

// DisplayField devuelve el campo "visible" de la entidad: nombre/name y si no
// existe, el primer campo declarado.
func (e *Entity) DisplayField() string {
	for _, candidate := range []string{"nombre", "name", "etiqueta", "label"} {
		if _, ok := e.Field(candidate); ok {
			return candidate
		}
	}
	if len(e.Campos) > 0 {
		return e.Campos[0].Nombre
	}
	return "id"
}

// SourceParts separa una fuente "conexion.esquema.tabla".
//
// Formatos aceptados:
//
//	tabla                        -> conn="", schema="", table="tabla"
//	esquema.tabla                -> conn="", schema="esquema", table="tabla"
//	conexion.esquema.tabla       -> conn="conexion", schema="esquema", table="tabla"
//	conexion.tabla               -> conn="conexion", schema="", table="tabla"
func SourceParts(source string) (conn, schema, table string, err error) {
	parts := strings.Split(strings.TrimSpace(source), ".")
	switch len(parts) {
	case 1:
		if parts[0] == "" {
			return "", "", "", fmt.Errorf("fuente vacía")
		}
		return "", "", parts[0], nil
	case 2:
		if parts[0] == "" || parts[1] == "" {
			return "", "", "", fmt.Errorf("fuente inválida %q", source)
		}
		return "", parts[0], parts[1], nil
	case 3:
		if parts[0] == "" || parts[1] == "" || parts[2] == "" {
			return "", "", "", fmt.Errorf("fuente inválida %q", source)
		}
		return parts[0], parts[1], parts[2], nil
	default:
		return "", "", "", fmt.Errorf("fuente inválida %q: se esperaba conexion.esquema.tabla", source)
	}
}
