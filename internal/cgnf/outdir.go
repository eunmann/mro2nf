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

// numberedModule matches the modules mro2nf v0.6 wrote in subworkflowDir.
var numberedModule = regexp.MustCompile(`^W[0-9]+\.nf$`)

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

	if _, err := removeModules(filepath.Join(dir, subworkflowDir), true); err != nil {
		return fmt.Errorf("emit: %w", err)
	}

	return nil
}

// removeModules removes from dir, subworkflowDir or a dir below it, the
// modules mro2nf wrote, and each dir that leaves empty, and reports whether
// it left none.
func removeModules(dir string, top bool) (bool, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}

	if err != nil {
		return false, fmt.Errorf("list modules: %w", err)
	}

	left := len(entries)

	for _, e := range entries {
		path := filepath.Join(dir, e.Name())

		remove, err := generated(path, e, top)
		if err != nil {
			return false, err
		}

		if !remove {
			continue
		}

		if err := os.Remove(path); err != nil {
			return false, fmt.Errorf("remove module: %w", err)
		}

		left--
	}

	return left == 0, nil
}

// generated reports whether e, the entry at path of a dir of modules, holds
// nothing but what mro2nf wrote: a module, or a dir that removeModules
// leaves empty.
func generated(path string, e fs.DirEntry, top bool) (bool, error) {
	switch {
	case e.IsDir():
		empty, err := removeModules(path, false)

		return empty, err
	case top:
		return numberedModule.MatchString(e.Name()), nil
	case e.Name() != "main.nf" || !e.Type().IsRegular():
		return false, nil
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read module: %w", err)
	}

	return strings.HasPrefix(string(raw), moduleHeader), nil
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
