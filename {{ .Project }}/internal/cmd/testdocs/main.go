package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
)

func main() {
	inputDir := flag.String("input-dir", "", "directory containing recorded traffic jsonl files")
	sourceDir := flag.String("source", "internal", "Go source directory for handler analysis")
	configDir := flag.String("config-dir", "conf", "configuration directory")
	output := flag.String("output", "internal/docs/openapi.yaml", "generated OpenAPI file")
	title := flag.String("title", "HTTP API", "OpenAPI title")
	flag.Parse()

	if strings.TrimSpace(*inputDir) == "" {
		_, _ = fmt.Fprintln(os.Stderr, "testdocs: -input-dir is required")
		os.Exit(1)
	}
	if err := run(*inputDir, *sourceDir, *configDir, *output, *title); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "testdocs: %v\n", err)
		os.Exit(1)
	}
}
