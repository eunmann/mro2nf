package cg

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/eunmann/mro2nf/internal/shim"
	"github.com/eunmann/mro2nf/internal/types"
	"github.com/martian-lang/martian/martian/core"
	"github.com/martian-lang/martian/martian/syntax"
)

// OutsSpec is the pipeline outs a task publishes.
type OutsSpec struct {
	// In are the staged outs of the stages the pipeline outs read, and
	// Values those it got as value records (Post's Values).
	In, Values []string
	// Refs is the dir of the leaves the task staged by reference, which
	// the staged outs name by their origin where none of In holds them
	// (shim.Staged.Leaves).
	Refs string
	// Locations maps each staged outs bundle, and each bundle holding a
	// leaf staged by reference, by its absolute path, to where its
	// producing task's work dir keeps it: the name of a file the pipeline
	// outs leave unpublished.
	Locations map[string]string
	// EntryFiles maps each entry file value the task staged to the path it
	// reads it at (StagedEntryFiles).
	EntryFiles map[string]string
	// Work is the dir the pipestance is reconstructed in.
	Work string
	// Manifest receives the published tree as the run publishes it: a JSON
	// array of its entries, each with its path in the tree and where the
	// task that wrote it keeps it. OutsJSON receives the outs JSON that names
	// each published file by its path in the tree.
	Manifest, OutsJSON string
}

// WriteOuts resolves the invocation's pipeline outs (core/resolve.go:184
// resolvePipelineOutputs), checks them as mrp does, and publishes them as
// mrp does, with Martian's own post-processing (core/post_process.go) on a
// pipestance reconstructed from them. Then it writes the manifest of the
// published tree and the outs JSON naming it. Post-processing reads no
// file's bytes, so the staged outs may be their skeletons
// (shim.ExpandSkeleton).
func (g *Graph) WriteOuts(spec OutsSpec) error {
	staged, err := shim.NewStaged(append(slices.Clone(spec.In), spec.Refs)...)
	if err != nil {
		return fmt.Errorf("pipeline outs: %w", err)
	}

	if err := staged.Restore(); err != nil {
		return fmt.Errorf("pipeline outs: %w", err)
	}

	refs, err := staged.Leaves()
	if err != nil {
		return fmt.Errorf("pipeline outs: %w", err)
	}

	s, err := g.stage(spec.In, spec.Values, refs)
	if err != nil {
		return err
	}

	v, shape, err := g.pipelineOuts(s)
	if err != nil {
		return err
	}

	params, err := g.Params(g.root.Call().DecId, types.RoleOut)
	if err != nil {
		return fmt.Errorf("pipeline outs: %w", err)
	}

	ps, err := newPipestance(spec, s.outsItems(), forkShape{tbl: g.Table(), params: params, typ: shape})
	if err != nil {
		return err
	}

	fork0 := filepath.Join(ps.dir, g.root.Call().Id, "fork0")
	if err := ps.reconstruct(v, filepath.Join(fork0, "_outs")); err != nil {
		return err
	}

	if err := g.postProcess(ps.dir); err != nil {
		return err
	}

	outs, err := ps.published(filepath.Join(fork0, "_outs"))
	if err != nil {
		return err
	}

	if err := ps.manifest(spec.Manifest); err != nil {
		return err
	}

	return writeJSONFile(spec.OutsJSON, outs)
}

// pipelineOuts resolves the invocation's pipeline outs from the staged
// stage outs and checks them, as mrp does (mrcore PipelineOutputs). It
// returns them with their type, an array or a map of the pipeline's outs
// for a top-level map call.
func (g *Graph) pipelineOuts(s *stagedStore) (json.Marshaler, syntax.Type, error) {
	ro := g.root.ResolvedOutputs()
	if ro == nil || ro.Exp == nil {
		return core.MarshalerMap{}, nil, nil
	}

	r := &resolver{g: g, st: s}

	v, t, err := r.core().PipelineOutputs(g.root.GetFqid(), nil)
	if err != nil {
		return nil, nil, fmt.Errorf("pipeline outs: %w", err)
	}

	return v, t, nil
}

// postProcess runs Martian's PostProcess on the pipestance at ps. It builds
// the pipestance as Martian does (core/runtime.go instantiatePipeline), of
// the top node alone (publishedNode). It needs no job manager, so the
// runtime is built without the one NewRuntime reads from Martian's install.
func (g *Graph) postProcess(ps string) error {
	opts := core.DefaultRuntimeOptions()
	opts.VdrMode = core.VdrDisable
	rt := &core.Runtime{Config: &opts}

	pipe, err := core.NewPipestance(core.NewTopNode(rt, "", ps, g.mroPaths, "", nil, nil, g.types), publishedNode(g.root), nil)
	if err != nil {
		return fmt.Errorf("post-process %s: %w", ps, err)
	}

	pipe.PostProcess()

	return nil
}

// publishedNode is root as PostProcess reads it: its forks, its outs' type
// and the outs JSON its fork dir holds (core/post_process.go
// Fork.postProcess), and nothing of the nodes below. Building those makes
// their forks, which panics on a map call nested in another whose elements
// are all known to be empty (core/fork.go ForkIdSet.expandStaticForks), and
// restoring them, as a reattach does, panics on a gate a stage below a
// run-time fork decides (getDisabledSource). A pipestance looks up the nodes
// its outs and retains name, so the copy names none.
func publishedNode(root *syntax.CallGraphPipeline) *syntax.CallGraphPipeline {
	node := *root
	node.Children, node.Retain = nil, nil

	if outs := root.Outputs; outs != nil {
		node.Outputs = &syntax.ResolvedBinding{Exp: new(syntax.NullExp), Type: outs.Type}
	}

	return &node
}
