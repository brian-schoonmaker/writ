// Command blueprint prints a Render Blueprint (render.yaml) as JSON, so
// scripts can read it with jq: go run ./tools/blueprint render.yaml
package main

import (
	"fmt"
	"os"

	"sigs.k8s.io/yaml"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: blueprint render.yaml")
		os.Exit(2)
	}
	b, err := os.ReadFile(os.Args[1]) //nolint:gosec // a developer tool reading the file it was given
	if err == nil {
		b, err = yaml.YAMLToJSON(b)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "blueprint:", err)
		os.Exit(1)
	}
	fmt.Println(string(b))
}
