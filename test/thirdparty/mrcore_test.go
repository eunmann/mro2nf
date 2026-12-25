package thirdparty

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// mrcoreAdaptedFile is the file of internal/mrcore that holds the
// declarations it adapts from core; its other copies are core's own source.
const mrcoreAdaptedFile = "adapted.go"

// mrcoreCopies are the files of internal/mrcore that copy Martian core.
func mrcoreCopies() []string {
	return []string{"fork.go", "resolve.go", "convert.go", "stage.go", mrcoreAdaptedFile}
}

// coreSources are the files of Martian core internal/mrcore copies from.
func coreSources() []string {
	return []string{
		"martian/core/fork.go", "martian/core/resolve.go", "martian/core/runtime.go",
		"martian/core/node.go", "martian/core/stage.go", "martian/core/pipestance.go",
		"martian/core/argument_map.go",
	}
}

// adaptation is a declaration internal/mrcore changes from core: the digest
// (declDigest) of the core source it was adapted from, and what it changes.
type adaptation struct{ core, why string }

// mrcoreAdapted are the declarations internal/mrcore changes from core:
// everything else it copies is core's own source.
func mrcoreAdapted() map[string]adaptation {
	return map[string]adaptation{
		"type TopNode":                   {"6027bd994278", "the call graph's nodes and a Store of what one task staged, in place of a pipestance"},
		"type Node":                      {"41d68e3bf3b2", "the call graph node, its forks, and its views scoped to a fork"},
		"type Fork":                      {"5aa2996bf7cd", "the fork id and name, and core's DisabledState as a flag"},
		"var missingValueError":          {"b13b3d870e85", "ErrNoElement, which a missing key's error wraps so a binding reading it still runs"},
		"(*Node).resolveInputs":          {"0a59a4a5ed1b", "a job's _args only (no keep-split), no read limit, a not-ready read fails"},
		"(*TopNode).resolveMerge":        {"95a52a8cb424", "getParts' errors are returned, not also printed; a merge over a source of unknown kind that forks nothing fails as unmapped"},
		"(*TopNode).getParts":            {"9e09c353ab1a", "expands the bound node scoped to the fork (view), its table parts recomputed; a part left unstaged fails where it is read"},
		"(*TopNode).resolveSplit":        {"80bfa74d7924", "takes a staged, literal or merged element without resolving the collection (splitElement)"},
		"getArrayElement":                {"539a94960148", "an index past the end wraps ErrNoElement"},
		"(*Node).matchFork":              {"c0be1c4b22f7", "a determined fork id is the fork; others match within a scoped view"},
		"(*Node).matchForks":             {"596d3607f7e7", "matches within a scoped view"},
		"(*Fork).resolveRef":             {"cae47d99b2d6", "reads from the store what the reference reads of the outs; an unstaged read is not ready; Path's arrays as this package's"},
		"(*Fork).expandForkPart":         {"14753b3a0a8b", "the fork's disabled flag in place of its metadata state; ranges over the indices a task staged in place of the collection (staged)"},
		"(ForkId).getUnmatchedForkParts": {"0a69e70c5e22", "the bound node's forks scoped to the fork (view)"},
		"(*Fork).expandForkFromRef":      {"446b9708d4b2", "the bound node's forks scoped to the fork (view)"},
		"(*Node).expandForks":            {"c9dbba38339f", "an expansion error is kept on the node, not written to the fork's metadata; one reading what is not staged leaves that fork unexpanded"},
		"(*Fork).getDisabledSource":      {"b03fb27b1993", "a not-ready binding fails, unless the store takes it as open"},
		"(*Node).GetFQName":              {"79a8db82cf12", "the node's fqid, with no pipestance name"},
		"(*Fork).updateId":               {"d6f2dcd50a2a", "sets the fork id and a name keyed by it, with no pipestance paths"},
		"(*Fork).writeDisable":           {"c56fb55d3cb2", "marks the fork disabled; its outs read null (Fork.outs)"},
		"(*Fork).disabled":               {"3f4d4f814f13", "no read size limit; a not-ready binding fails"},
		"(*Node).resolvePipelineOutputs": {"5d40a18a92e9", "no read size limit; a not-ready binding fails"},
	}
}

// declSources maps each package-level declaration in the Go file at path to
// its source without comments: a function by receiver and name, and each
// type, var and const by its keyword and name, one per spec of a group.
func declSources(path string) (map[string]string, error) {
	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}

	out := map[string]string{}

	for _, d := range f.Decls {
		var nodes map[string]ast.Node

		switch d := d.(type) {
		case *ast.FuncDecl:
			nodes = map[string]ast.Node{funcKey(d): d}
		case *ast.GenDecl:
			nodes = specKeys(d)
		}

		for k, n := range nodes {
			var buf bytes.Buffer
			if err := printer.Fprint(&buf, fset, n); err != nil {
				return nil, fmt.Errorf("print %s: %w", k, err)
			}

			out[k] = buf.String()
		}
	}

	return out, nil
}

// specKeys keys each spec of a type, var or const declaration by its
// keyword and the names it declares.
func specKeys(d *ast.GenDecl) map[string]ast.Node {
	out := map[string]ast.Node{}

	for _, s := range d.Specs {
		switch s := s.(type) {
		case *ast.TypeSpec:
			out[d.Tok.String()+" "+s.Name.Name] = s
		case *ast.ValueSpec:
			names := make([]string, len(s.Names))
			for i, n := range s.Names {
				names[i] = n.Name
			}

			out[d.Tok.String()+" "+strings.Join(names, ", ")] = s
		}
	}

	return out
}

func funcKey(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}

	recv := fn.Recv.List[0].Type
	star := ""

	if s, ok := recv.(*ast.StarExpr); ok {
		recv, star = s.X, "*"
	}

	name := "?"
	if id, ok := recv.(*ast.Ident); ok {
		name = id.Name
	}

	return "(" + star + name + ")." + fn.Name.Name
}

// coreDecls are the package-level declarations of the core source files in
// moduleDir.
func coreDecls(moduleDir string) (map[string]string, error) {
	out := map[string]string{}

	for _, src := range coreSources() {
		decls, err := declSources(filepath.Join(moduleDir, filepath.FromSlash(src)))
		if err != nil {
			return nil, err
		}

		maps.Copy(out, decls)
	}

	return out, nil
}

// declDigest identifies the source of a declaration (declSources).
func declDigest(src string) string {
	sum := sha256.Sum256([]byte(src))

	return hex.EncodeToString(sum[:6])
}

// declDrift is how ours, the copy of core's declaration k in the file name,
// drifts from what mrcoreAdapted declares of it, "" when it does not.
func declDrift(name, k, ours, core string) string {
	adapted, declared := mrcoreAdapted()[k]

	switch {
	case core != ours && !declared:
		return k + " differs from core undeclared"
	case core == ours && declared:
		return k + " is declared adapted but matches core"
	case declared && name != mrcoreAdaptedFile:
		return k + " is adapted outside " + mrcoreAdaptedFile
	case declared && adapted.core != declDigest(core):
		return "core changed " + k + " since it was adapted; carry the change over, then record core " + declDigest(core)
	default:
		return ""
	}
}

// mrcoreDrift lists how the copied files of internal/mrcore differ from the
// core source in moduleDir beyond the declared adaptations: a declaration
// core does not make, one that differs undeclared or outside the adapted
// file, a declared adaptation that no longer differs, or one whose original
// core has changed since.
func mrcoreDrift(mrcoreDir, moduleDir string) ([]string, error) {
	theirs, err := coreDecls(moduleDir)
	if err != nil {
		return nil, err
	}

	var drift []string

	seen := map[string]bool{}
	adapted := mrcoreAdapted()

	for _, name := range mrcoreCopies() {
		ours, err := declSources(filepath.Join(mrcoreDir, name))
		if err != nil {
			return nil, err
		}

		for _, k := range slices.Sorted(maps.Keys(ours)) {
			seen[k] = true

			if core, ok := theirs[k]; !ok {
				drift = append(drift, name+": "+k+" is not core's; mro2nf's own code belongs outside the copies")
			} else if d := declDrift(name, k, ours[k], core); d != "" {
				drift = append(drift, name+": "+d)
			}
		}
	}

	for _, k := range slices.Sorted(maps.Keys(adapted)) {
		if !seen[k] {
			drift = append(drift, k+" is declared adapted but not copied")
		}
	}

	return drift, nil
}

// TestMrcoreDrift: the check names an undeclared change to a copied
// function or package-level var, a function or type core does not declare,
// a declared adaptation that matches core again, and one core has changed.
func TestMrcoreDrift(t *testing.T) {
	ours, module := t.TempDir(), t.TempDir()

	write := func(dir, name, src string) {
		t.Helper()

		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, src := range coreSources() {
		write(module, src, "package core\n")
	}

	for _, name := range mrcoreCopies() {
		write(ours, name, "package mrcore\n")
	}

	write(module, "martian/core/resolve.go", "package core\n\nfunc getElement() int { return 1 }\n\nfunc getArrayElement() int { return 1 }\n\n"+
		"func (n *Node) matchFork() int { return 1 }\n\nfunc (f *Fork) updateId() int { return 1 }\n\nvar errA, errB = 1, 2\n\nconst limit = 3\n")
	write(ours, "resolve.go", "package mrcore\n\nfunc getElement() int { return 2 }\n\nfunc mine() {}\n\n"+
		"func (n *Node) matchFork() int { return 2 }\n\nvar errA, errB = 1, 3\n\nconst limit = 3\n\ntype own struct{}\n")
	write(ours, mrcoreAdaptedFile, "package mrcore\n\nfunc getArrayElement() int { return 1 }\n\nfunc (f *Fork) updateId() int { return 2 }\n")

	drift, err := mrcoreDrift(ours, module)
	if err != nil {
		t.Fatal(err)
	}

	got := strings.Join(drift, "\n")
	for _, want := range []string{
		"getElement differs from core undeclared",
		"mine is not core's",
		"getArrayElement is declared adapted but matches core",
		"(*Node).matchFork is adapted outside adapted.go",
		"(*TopNode).getParts is declared adapted but not copied",
		"var errA, errB differs from core undeclared",
		"type own is not core's",
		"core changed (*Fork).updateId since it was adapted",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("drift lacks %q:\n%s", want, got)
		}
	}

	if strings.Contains(got, "const limit") {
		t.Errorf("drift names a const that matches core:\n%s", got)
	}
}

// TestMrcoreMatchesCore fails, naming each declaration, when internal/mrcore's
// copies of Martian core's runtime resolution drift from the core go.mod
// pins beyond the adaptations it declares, so a pin bump shows what core
// changed in the logic mro2nf runs.
func TestMrcoreMatchesCore(t *testing.T) {
	dir, err := ModuleDir(t.Context(), repoRoot, Vendored()[vendorMartian])
	if err != nil {
		t.Fatal(err)
	}

	drift, err := mrcoreDrift(filepath.Join(repoRoot, "internal", "mrcore"), dir)
	if err != nil {
		t.Fatal(err)
	}

	if len(drift) > 0 {
		t.Errorf("internal/mrcore drifted from %s:\n%s", dir, strings.Join(drift, "\n"))
	}
}
