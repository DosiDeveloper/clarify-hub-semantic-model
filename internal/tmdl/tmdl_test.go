package tmdl

import (
	"strings"
	"testing"

	"github.com/dosideveloper/semantic-engine/internal/model"
)

func TestParseValidDocument(t *testing.T) {
	src := `/// Modelo de prueba
model demo
	description: Demo

connection local
	type: duckdb
	path: "../data/app.duckdb"
	csvDir: "../data"
	passwordEnv: APP_PASSWORD

/// Ventas diarias
table venta
	label: Venta
	source: local.main.ventas

	column id
		dataType: int64
		label: ID
	column fecha
		dataType: dateTime
	column monto
		dataType: decimal
	column activo
		dataType: boolean
	column nombre
		dataType: string

	/// Total vendido
	measure total = SUM(monto)
		label: Total
		formatString: #,##0.00
		dependsOn: monto
	measure ticket_metrx = DIVIDE(SUM(venta[monto]), COUNTROWS(venta))
		language: metrx
	fence
	measure multilinea = <<FENCE>>
		SUM(monto) / COUNT(*)
		<<FENCE>>

	segment activos
		label: Activos
		condition: activo = TRUE

table producto
	source: local.main.productos
	column id
		dataType: int64
	column nombre
		dataType: string

relationship venta_producto
	fromColumn: venta.id
	toColumn: producto.id
	fromCardinality: many
	toCardinality: one
`
	src = strings.ReplaceAll(src, "<<FENCE>>", "```")
	src = strings.ReplaceAll(src, "\tfence\n", "")
	doc, issues := ParseFiles([]File{{Name: "model.tmdl", Content: src}})
	if len(issues) > 0 {
		t.Fatalf("issues inesperados: %v", issues)
	}
	if doc.ModelName != "demo" {
		t.Errorf("ModelName = %q", doc.ModelName)
	}
	conn, ok := doc.Connections["local"]
	if !ok {
		t.Fatal("falta conexión local")
	}
	if conn.Tipo != "duckdb" || conn.Path != "../data/app.duckdb" || conn.CSVDir != "../data" || conn.PasswordEnv != "APP_PASSWORD" {
		t.Errorf("conn = %+v", conn)
	}
	if len(doc.Tables) != 2 {
		t.Fatalf("tablas = %d", len(doc.Tables))
	}
	venta := doc.Tables[0].Entity
	if venta.Nombre != "venta" || venta.Etiqueta != "Venta" || venta.Fuente != "local.main.ventas" || venta.Descripcion != "Ventas diarias" {
		t.Errorf("venta = %+v", venta)
	}
	types := map[string]string{}
	for _, f := range venta.Campos {
		types[f.Nombre] = f.Tipo
	}
	wantTypes := map[string]string{
		"id": model.TypeInt, "fecha": model.TypeDate, "monto": model.TypeFloat,
		"activo": model.TypeBool, "nombre": model.TypeString,
	}
	for name, want := range wantTypes {
		if types[name] != want {
			t.Errorf("campo %s tipo = %q, quiero %q", name, types[name], want)
		}
	}
	if len(venta.Metricas) != 3 {
		t.Fatalf("métricas = %d", len(venta.Metricas))
	}
	m := venta.Metricas[0]
	if m.Nombre != "total" || m.Language() != "sql" || m.Formula != "SUM(monto)" || m.Etiqueta != "Total" || m.Formato != "#,##0.00" || len(m.Dependencias) != 1 || m.Dependencias[0] != "monto" {
		t.Errorf("medida total = %+v", m)
	}
	if m := venta.Metricas[1]; m.Language() != "metrx" || m.Expression() != "DIVIDE(SUM(venta[monto]), COUNTROWS(venta))" {
		t.Errorf("medida metrx = %+v", m)
	}
	if m := venta.Metricas[2]; m.Language() != "sql" || strings.TrimSpace(m.Formula) != "SUM(monto) / COUNT(*)" {
		t.Errorf("medida multilínea = %+v", m)
	}
	if len(venta.Segmentos) != 1 || venta.Segmentos[0].Condicion != "activo = TRUE" || venta.Segmentos[0].Etiqueta != "Activos" {
		t.Errorf("segmentos = %+v", venta.Segmentos)
	}
	if len(doc.Relationships) != 1 {
		t.Fatalf("relaciones = %d", len(doc.Relationships))
	}
	rel := doc.Relationships[0]
	if rel.FromTable != "venta" || rel.FromCol != "id" || rel.ToTable != "producto" || rel.ToCol != "id" || rel.Kind != model.RelManyToOne {
		t.Errorf("relación = %+v", rel)
	}
	if rel.On() != "venta.id = producto.id" {
		t.Errorf("On() = %q", rel.On())
	}
}

func TestParseInlineSegmentAndRelationshipCardinalities(t *testing.T) {
	src := `table a
	column id
		dataType: int
	segment solo_uno = id = 1

table b
	column id
		dataType: int
	column a_id
		dataType: int

relationship uno_uno
	fromColumn: b.a_id
	toColumn: a.id
	fromCardinality: one
	toCardinality: one

relationship uno_muchos
	fromColumn: a.id
	toColumn: b.a_id
	fromCardinality: one
	toCardinality: many

relationship muchos_muchos
	fromColumn: b.a_id
	toColumn: a.id
	fromCardinality: many
	toCardinality: many
`
	doc, issues := ParseFiles([]File{{Name: "m.tmdl", Content: src}})
	if len(issues) > 0 {
		t.Fatalf("issues: %v", issues)
	}
	seg := doc.Tables[0].Entity.Segmentos[0]
	if seg.Nombre != "solo_uno" || seg.Condicion != "id = 1" {
		t.Errorf("segmento inline = %+v", seg)
	}
	if len(doc.Relationships) != 3 {
		t.Fatalf("relaciones = %d", len(doc.Relationships))
	}
	if doc.Relationships[0].Kind != model.RelOneToOne {
		t.Errorf("uno_uno = %q", doc.Relationships[0].Kind)
	}
	if doc.Relationships[1].Kind != model.RelOneToMany {
		t.Errorf("uno_muchos = %q", doc.Relationships[1].Kind)
	}
	if doc.Relationships[2].Kind != model.RelManyToMany {
		t.Errorf("muchos_muchos = %q", doc.Relationships[2].Kind)
	}
}

func TestParseInvalidSyntaxIssues(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{name: "declaración desconocida", src: "entidades:\n  venta: {}\n", want: "no reconocida"},
		{name: "tabla sin nombre", src: "table\n", want: "sin nombre"},
		{name: "medida sin igual", src: "table t\n\tmeasure m SUM(x)\n", want: "falta '='"},
		{name: "medida vacía", src: "table t\n\tmeasure m =\n", want: "fórmula vacía"},
		{name: "lenguaje inválido", src: "table t\n\tmeasure m = SUM(x)\n\t\tlanguage: pascal\n", want: "inválido"},
		{name: "relación sin columnas", src: "relationship r\n\tfromCardinality: many\n", want: "falta fromColumn"},
		{name: "cardinalidad inválida", src: "table a\n\tcolumn id\n\t\tdataType: int\ntable b\n\tcolumn id\n\t\tdataType: int\nrelationship r\n\tfromColumn: a.id\n\ttoColumn: b.id\n\tfromCardinality: lots\n", want: "cardinalidades inválidas"},
		{name: "conexión sin nombre", src: "connection\n\ttype: duckdb\n", want: "sin nombre"},
		{name: "puerto inválido", src: "connection pg\n\ttype: postgres\n\tport: abc\n", want: "puerto inválido"},
		{name: "seed inválido", src: "connection local\n\ttype: duckdb\n\tseed: quizas\n", want: "seed inválido"},
		{name: "bloque sin cerrar", src: "table t\n\tmeasure m = " + "`" + "`" + "`" + "\n\tSUM(x)\n", want: "sin cerrar"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, issues := ParseFiles([]File{{Name: "x.tmdl", Content: tc.src}})
			joined := strings.Join(issues, " | ")
			if !strings.Contains(joined, "TMDL inválido") || !strings.Contains(joined, tc.want) {
				t.Errorf("issues = %q, esperaba TMDL inválido y %q", joined, tc.want)
			}
		})
	}
}

func TestParseEmptyModel(t *testing.T) {
	doc, issues := ParseFiles([]File{{Name: "model.tmdl", Content: "model empty\n"}})
	if len(issues) > 0 {
		t.Fatalf("issues: %v", issues)
	}
	if doc.ModelName != "empty" || len(doc.Tables) != 0 {
		t.Errorf("doc = %+v", doc)
	}
}

func TestParseConnectionsOnly(t *testing.T) {
	conns, issues := ParseConnections(File{Name: "connections.tmdl", Content: `
connection ventas
	type: postgres
	host: localhost
	port: 5432
	dbName: ventas
	user: app
	sslMode: disable
`})
	if len(issues) > 0 {
		t.Fatalf("issues: %v", issues)
	}
	c, ok := conns["ventas"]
	if !ok {
		t.Fatal("falta ventas")
	}
	if c.Tipo != "postgres" || c.Host != "localhost" || c.Port != 5432 || c.DBName != "ventas" || c.User != "app" || c.SSLMode != "disable" {
		t.Errorf("conn = %+v", c)
	}
}
