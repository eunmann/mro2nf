package cgnf

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/eunmann/mro2nf/internal/fileio"
)

var (
	errNoOutDir   = errors.New("the output directory has no name: pass -o <dir>, or -o . for the working directory")
	errForeignDir = errors.New("the output directory is not empty and holds no project mro2nf v0.6.0 or later emitted, so its files would be lost: pass a new or empty directory")
)

// schemaFile is the file an out dir is recognized by: every release since
// v0.6.0 gives the params schema an $id below schemaURN.
const (
	schemaFile = "nextflow_schema.json"
	schemaURN  = "urn:mro2nf:"
)

// generatedModule matches the modules scopes names below subworkflowDir.
var generatedModule = regexp.MustCompile(`^W[0-9]+\.nf$`)

// checkOutDir refuses an out dir whose files are not mro2nf's to replace.
func checkOutDir(dir string) error {
	if dir == "" {
		return fmt.Errorf("emit: %w", errNoOutDir)
	}

	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(entries) == 0 {
		return nil
	}

	if err != nil {
		return fmt.Errorf("emit: %w", err)
	}

	var schema struct {
		ID string `json:"$id"`
	}

	raw, err := os.ReadFile(filepath.Join(dir, schemaFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("emit: %w", err)
	}

	if json.Unmarshal(raw, &schema) != nil || !strings.HasPrefix(schema.ID, schemaURN) {
		return fmt.Errorf("emit: %w: %s", errForeignDir, dir)
	}

	return nil
}

// writeProject writes files into dir in place of the project it holds, and
// leaves every other file there: the user's own, and a run's work dir and
// results. It writes schemaFile first, so checkOutDir accepts a dir whose
// emit was interrupted.
func writeProject(dir string, files map[string]string) error {
	if err := removeStale(dir); err != nil {
		return err
	}

	names := slices.Sorted(maps.Keys(files))
	names = append([]string{schemaFile}, slices.DeleteFunc(names, func(n string) bool { return n == schemaFile })...)

	for _, name := range names {
		if err := writeFile(filepath.Join(dir, name), files[name], fileMode(name)); err != nil {
			return err
		}
	}

	return nil
}

// removeStale removes from dir the generated files whose names depend on
// the pipeline, which the next project may not overwrite: the copy of the
// .mro files and the sub-workflow modules.
func removeStale(dir string) error {
	if err := os.RemoveAll(filepath.Join(dir, mroAssets)); err != nil {
		return fmt.Errorf("emit: %w", err)
	}

	subs := filepath.Join(dir, subworkflowDir)

	entries, err := os.ReadDir(subs)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("emit: %w", err)
	}

	for _, e := range entries {
		if !generatedModule.MatchString(e.Name()) {
			continue
		}

		if err := os.Remove(filepath.Join(subs, e.Name())); err != nil {
			return fmt.Errorf("emit: %w", err)
		}
	}

	return nil
}

func writeFile(path, body string, mode os.FileMode) error {
	if err := fileio.Write(path, []byte(body)); err != nil {
		return fmt.Errorf("emit: %w", err)
	}

	if err := os.Chmod(path, mode); err != nil {
		return fmt.Errorf("emit: %w", err)
	}

	return nil
}
