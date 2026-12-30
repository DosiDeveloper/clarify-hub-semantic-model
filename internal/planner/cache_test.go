package planner

import (
	"testing"
	"time"

	"github.com/dosideveloper/semantic-engine/internal/query"
)

func sampleResult() *query.Result {
	return &query.Result{
		Columns: []string{"producto", "gasto_total"},
		Rows:    [][]any{{"Pan", 120.5}},
		SQL:     "SELECT 1",
	}
}

func TestCacheGetSetAndClone(t *testing.T) {
	c := NewCache(time.Minute)
	res := sampleResult()
	c.Set("k", res, []string{"compra"})
	res.Rows[0][0] = "mutado"
	got, ok := c.Get("k")
	if !ok {
		t.Fatal("esperaba hit")
	}
	if got.Rows[0][0] != "Pan" {
		t.Errorf("la caché no aisló la copia: %v", got.Rows[0][0])
	}
	got.Rows[0][0] = "otro"
	again, _ := c.Get("k")
	if again.Rows[0][0] != "Pan" {
		t.Error("mutar el resultado devuelto afectó la caché")
	}
	if c.Len() != 1 {
		t.Errorf("Len = %d", c.Len())
	}
}

func TestCacheTTLExpiry(t *testing.T) {
	c := NewCache(10 * time.Second)
	now := time.Unix(1000, 0)
	c.now = func() time.Time { return now }
	c.Set("k", sampleResult(), nil)
	now = now.Add(9 * time.Second)
	if _, ok := c.Get("k"); !ok {
		t.Fatal("debería seguir vigente a los 9s")
	}
	now = now.Add(2 * time.Second)
	if _, ok := c.Get("k"); ok {
		t.Fatal("debería haber expirado a los 11s")
	}
	if c.Len() != 0 {
		t.Errorf("entrada expirada no fue eliminada, Len=%d", c.Len())
	}
}

func TestCacheDisabled(t *testing.T) {
	c := NewCache(0)
	c.Set("k", sampleResult(), nil)
	if _, ok := c.Get("k"); ok {
		t.Error("caché con ttl 0 no debería guardar")
	}
	var nilCache *Cache
	nilCache.Clear()
	nilCache.InvalidateEntities("x")
	if _, ok := nilCache.Get("k"); ok {
		t.Error("nil cache no debería devolver nada")
	}
	nilCache.Set("k", sampleResult(), nil)
}

func TestCacheInvalidateEntities(t *testing.T) {
	c := NewCache(time.Minute)
	c.Set("a", sampleResult(), []string{"compra", "producto"})
	c.Set("b", sampleResult(), []string{"receta"})
	c.InvalidateEntities("producto")
	if _, ok := c.Get("a"); ok {
		t.Error("a debió invalidarse por producto")
	}
	if _, ok := c.Get("b"); !ok {
		t.Error("b no debía invalidarse")
	}
	c.Clear()
	if c.Len() != 0 {
		t.Error("Clear no vació la caché")
	}
}

func TestKeyChanges(t *testing.T) {
	q := query.Query{Entity: "compra", Metrics: []string{"gasto_total"}, Dimensions: []string{"producto"}}
	k1 := Key(1, "local", q)
	k2 := Key(2, "local", q)
	k3 := Key(1, "otra", q)
	q2 := q
	q2.Limit = 5
	k4 := Key(1, "local", q2)
	for i, pair := range [][2]string{{k1, k2}, {k1, k3}, {k1, k4}} {
		if pair[0] == pair[1] {
			t.Errorf("caso %d: claves iguales", i)
		}
	}
	if Key(1, "local", q) != k1 {
		t.Error("la clave debe ser determinista")
	}
}
