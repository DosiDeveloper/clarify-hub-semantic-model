// Package engine es la API pública importable del motor semántico.
package engine

import (
	"time"

	"github.com/dosideveloper/semantic-engine/internal/errs"
	"github.com/dosideveloper/semantic-engine/internal/query"
)

// Aliases de tipos del AST/resultado para que los consumidores solo importen
// este paquete.
type (
	Query   = query.Query
	Filter  = query.Filter
	OrderBy = query.OrderBy
	Result  = query.Result
	Error   = errs.Error
)

// Config configura el motor.
type Config struct {
	ModelsPath      string
	ConnectionsPath string
	// CacheTTL es el tiempo de vida de la caché semántica. 0 usa 60s por
	// defecto; un valor negativo deshabilita la caché.
	CacheTTL time.Duration
	// QueryTimeout limita cada consulta. 0 usa 30s por defecto.
	QueryTimeout time.Duration
}

// ReloadResult es el resultado de recargar el modelo (en caliente o desde
// disco). Si falla, el catálogo anterior se conserva intacto.
type ReloadResult struct {
	OK       bool     `json:"ok"`
	Entities int      `json:"entities,omitempty"`
	Error    string   `json:"error,omitempty"`
	Errors   []string `json:"errors,omitempty"`
}

// ConnectionInfo es la conexión tal como la expone el protocolo RPC.
type ConnectionInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
}

// CreateConnectionInput es la entrada de la extensión connections.create.
type CreateConnectionInput struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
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
