// metrx-lsp es el Language Server Protocol (LSP) del lenguaje de consultas
// Metrx. Habla JSON-RPC con framing Content-Length por stdin/stdout; los logs
// van a stderr.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/dosideveloper/semantic-engine/internal/lsp"
	"github.com/dosideveloper/semantic-engine/pkg/engine"
)

const version = "0.1.0"

func main() {
	log.SetFlags(0)
	log.SetPrefix("[metrx-lsp] ")

	models := flag.String("models", "", "directorio o archivo TMDL de modelos (env CLARIFY_MODELS)")
	connections := flag.String("connections", "", "archivo connections.tmdl (env CLARIFY_CONNECTIONS)")
	showVersion := flag.Bool("version", false, "muestra la versión y sale")
	flag.Bool("stdio", true, "usar stdio (por defecto; se acepta por compatibilidad con editores)")
	flag.Parse()

	if *showVersion {
		fmt.Println("metrx-lsp " + version)
		return
	}

	modelsPath := discoverModels(*models)
	connPath := discoverConnections(*connections)

	var eng *engine.Engine
	if strings.TrimSpace(modelsPath) != "" {
		e, err := engine.New(engine.Config{
			ModelsPath:      modelsPath,
			ConnectionsPath: connPath,
			CacheTTL:        -1, // sin caché: el LSP no ejecuta consultas
		})
		if err != nil {
			log.Printf("aviso: no se pudo cargar el modelo %q: %s", modelsPath, engine.FormatError(err))
			log.Printf("aviso: el LSP seguirá solo con diagnósticos de sintaxis; corrige el modelo y reinícialo")
		} else {
			eng = e
			defer eng.Close()
			log.Printf("motor listo: modelos=%s conexiones=%s entidades=%d", modelsPath, connPath, len(eng.Catalog().Entities()))
		}
	} else {
		log.Printf("aviso: no se encontró modelo; solo diagnósticos de sintaxis (usa --models o CLARIFY_MODELS)")
	}

	server := lsp.NewServer(eng, os.Stderr)
	if err := server.Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
		log.Printf("error: %v", err)
		os.Exit(1)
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
	return findPath([]string{
		filepath.Join("config", "connections.tmdl"),
		filepath.Join("examples", "recipes", "connections.tmdl"),
		filepath.Join("clarify-hub-semantic-engine", "config", "connections.tmdl"),
		filepath.Join("clarify-hub-semantic-engine", "examples", "recipes", "connections.tmdl"),
		filepath.Join("semantic-engine", "config", "connections.tmdl"),
		filepath.Join("semantic-engine", "examples", "recipes", "connections.tmdl"),
	})
}

func findPath(candidates []string) string {
	var roots []string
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
			info, err := os.Stat(full)
			if err != nil {
				continue
			}
			if info.IsDir() {
				if hasTMDL(full) {
					return full
				}
			} else if strings.EqualFold(filepath.Ext(full), ".tmdl") {
				return full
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
