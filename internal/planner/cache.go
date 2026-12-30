// Package planner implementa la caché semántica con TTL e invalidación por
// entidad (lineage básico).
package planner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"github.com/dosideveloper/semantic-engine/internal/query"
)

type entry struct {
	result   *query.Result
	entities []string
	expires  time.Time
}

// Cache es una caché en memoria segura para concurrencia.
type Cache struct {
	mu      sync.Mutex
	ttl     time.Duration
	entries map[string]entry
	now     func() time.Time
}

// NewCache crea una caché con TTL. Si ttl <= 0 la caché queda deshabilitada.
func NewCache(ttl time.Duration) *Cache {
	return &Cache{
		ttl:     ttl,
		entries: map[string]entry{},
		now:     time.Now,
	}
}

// Key calcula la clave estable de una consulta: generación del catálogo,
// conexión efectiva y consulta normalizada.
func Key(generation uint64, connection string, q query.Query) string {
	payload := struct {
		Generation uint64      `json:"g"`
		Connection string      `json:"c"`
		Query      query.Query `json:"q"`
	}{Generation: generation, Connection: connection, Query: q}
	data, _ := json.Marshal(payload)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// MetrxKey calcula la clave estable de una consulta de Metrx:
// generación del catálogo, conexión efectiva y texto normalizado.
func MetrxKey(generation uint64, connection, text string) string {
	payload := struct {
		Generation       uint64 `json:"g"`
		Connection       string `json:"c"`
		Language         string `json:"l"`
		Metrx string `json:"fs"`
	}{Generation: generation, Connection: connection, Language: "metrx", Metrx: text}
	data, _ := json.Marshal(payload)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Get devuelve una copia del resultado si existe y no expiró.
func (c *Cache) Get(key string) (*query.Result, bool) {
	if c == nil || c.ttl <= 0 {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	if !e.expires.After(c.now()) {
		delete(c.entries, key)
		return nil, false
	}
	return e.result.Clone(), true
}

// Set guarda un resultado con TTL y las entidades de las que depende.
func (c *Cache) Set(key string, res *query.Result, entities []string) {
	if c == nil || c.ttl <= 0 || res == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = entry{
		result:   res.Clone(),
		entities: append([]string(nil), entities...),
		expires:  c.now().Add(c.ttl),
	}
}

// Clear vacía la caché (p. ej. al recargar el modelo).
func (c *Cache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.entries = map[string]entry{}
	c.mu.Unlock()
}

// InvalidateEntities elimina las entradas que dependen de alguna de las
// entidades indicadas.
func (c *Cache) InvalidateEntities(entities ...string) {
	if c == nil || len(entities) == 0 {
		return
	}
	drop := map[string]bool{}
	for _, e := range entities {
		drop[e] = true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		for _, dep := range e.entities {
			if drop[dep] {
				delete(c.entries, k)
				break
			}
		}
	}
}

// Len devuelve el número de entradas (para tests/observabilidad).
func (c *Cache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}
