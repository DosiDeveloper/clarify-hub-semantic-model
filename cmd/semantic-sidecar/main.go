// semantic-sidecar expone el motor semántico por JSON-RPC 2.0 (NDJSON) sobre
// stdin/stdout. Los logs van a stderr. Cero puertos abiertos.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dosideveloper/semantic-engine/internal/rpc"
	"github.com/dosideveloper/semantic-engine/pkg/engine"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("[semantic-sidecar] ")

	models := flag.String("models", "", "directorio o archivo TMDL de modelos (env CLARIFY_MODELS)")
	connections := flag.String("connections", "", "archivo connections.tmdl (env CLARIFY_CONNECTIONS)")
	cacheTTL := flag.Duration("cache-ttl", 60*time.Second, "TTL de la caché semántica (negativo para deshabilitar)")
	timeout := flag.Duration("query-timeout", 30*time.Second, "timeout por consulta")
	flag.Parse()

	modelsPath := discoverModels(*models)
	connPath := discoverConnections(*connections)

	if modelsPath == "" {
		// Arrancar con catálogo vacío: la UI puede cargar el modelo con model.reload.
		tmp, err := os.MkdirTemp("", "semantic-sidecar-models")
		if err != nil {
			log.Fatalf("no se pudo crear directorio temporal de modelos: %v", err)
		}
		defer os.RemoveAll(tmp)
		empty := filepath.Join(tmp, "model.tmdl")
		if err := os.WriteFile(empty, []byte("model empty\n"), 0o644); err != nil {
			log.Fatalf("no se pudo preparar catálogo vacío: %v", err)
		}
		modelsPath = tmp
		log.Printf("aviso: no se encontró un modelo; arrancando con catálogo vacío (usa --models o CLARIFY_MODELS)")
	}
	if connPath == "" {
		// Si el modelo referencia conexiones inline no hace falta archivo.
		connPath = ""
	}

	eng, err := engine.New(engine.Config{
		ModelsPath:      modelsPath,
		ConnectionsPath: connPath,
		CacheTTL:        *cacheTTL,
		QueryTimeout:    *timeout,
	})
	if err != nil {
		log.Fatalf("no se pudo iniciar el motor: %s", engine.FormatError(err))
	}
	defer eng.Close()
	log.Printf("motor listo: modelos=%s conexiones=%s entidades=%d", modelsPath, connPath, len(eng.Catalog().Entities()))

	server := rpc.NewServer(eng)
	if err := server.Serve(context.Background(), os.Stdin, os.Stdout, os.Stderr); err != nil {
		log.Fatalf("error en el loop RPC: %v", err)
	}
}

// discoverModels busca el modelo en: flag explícito, env, cwd y junto al
// ejecutable (subiendo directorios). Devuelve "" si no encuentra nada.
func discoverModels(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if env := os.Getenv("CLARIFY_MODELS"); env != "" {
		return env
	}
	return findPath([]string{
		"models",
		filepath.Join("examples", "recipes", "models"),
		// Layout de desarrollo: el sidecar vive en clarify-hub-desktop/binaries
		// y el repo del motor es hermano de clarify-hub-desktop y clarify-hub-web.
		filepath.Join("clarify-hub-semantic-engine", "models"),
		filepath.Join("clarify-hub-semantic-engine", "examples", "recipes", "models"),
		filepath.Join("semantic-engine", "models"),
		filepath.Join("semantic-engine", "examples", "recipes", "models"),
	})
}

func discoverConnections(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if env := os.Getenv("CLARIFY_CONNECTIONS"); env != "" {
		return env
	}
	found := findPath([]string{
		filepath.Join("config", "connections.tmdl"),
		filepath.Join("examples", "recipes", "connections.tmdl"),
		filepath.Join("clarify-hub-semantic-engine", "config", "connections.tmdl"),
		filepath.Join("clarify-hub-semantic-engine", "examples", "recipes", "connections.tmdl"),
		filepath.Join("semantic-engine", "config", "connections.tmdl"),
		filepath.Join("semantic-engine", "examples", "recipes", "connections.tmdl"),
	})
	return found
}

// findPath busca cada candidato relativo desde cwd (y sus ancestros) y desde
// el directorio del ejecutable subiendo hasta 5 niveles.
func findPath(candidates []string) string {
	roots := []string{}
	addAncestors := func(dir string) {
		for i := 0; i < 6; i++ {
			roots = append(roots, dir)
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		addAncestors(cwd)
	}
	if exe, err := os.Executable(); err == nil {
		addAncestors(filepath.Dir(exe))
	}
	for _, root := range roots {
		for _, cand := range candidates {
			full := filepath.Join(root, cand)
			if info, err := os.Stat(full); err == nil {
				if info.IsDir() {
					if hasTMDL(full) {
						return full
					}
				} else if isTMDL(full) {
					return full
				}
			}
		}
	}
	return ""
}

func hasTMDL(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !entry.IsDir() && strings.EqualFold(filepath.Ext(entry.Name()), ".tmdl") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func isTMDL(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".tmdl")
}
