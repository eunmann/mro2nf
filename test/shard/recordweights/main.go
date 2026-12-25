// Command recordweights rewrites the e2e shard weights of the tests a CI run
// ran, from its logs, read from stdin (make shard-weights, run from the repo
// root).
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/eunmann/mro2nf/test/shard"
)

const mode = 0o600 // of a new file; the committed one keeps its own

func main() {
	if err := record("test/shard/weights.json"); err != nil {
		fmt.Fprintln(os.Stderr, "recordweights:", err)
		os.Exit(1)
	}
}

func record(path string) error {
	ran, err := shard.Record(os.Stdin)
	if err != nil {
		return fmt.Errorf("record: %w", err)
	}

	weights, err := shard.Recorded()
	if err != nil {
		return fmt.Errorf("read the committed weights: %w", err)
	}

	data, err := json.MarshalIndent(shard.Merge(weights, ran), "", "  ")
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}

	if err := os.WriteFile(path, append(data, '\n'), mode); err != nil {
		return fmt.Errorf("write: %w", err)
	}

	return nil
}
