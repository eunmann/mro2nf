package cgnf

import (
	"errors"
	"fmt"

	"github.com/eunmann/mro2nf/internal/types"
)

// outsJSON is the outs JSON's name at the root of the published tree.
const outsJSON = "pipeline_outs.json"

var errOutsJSONName = errors.New("a pipeline output may not be published as " + outsJSON +
	", which holds the pipeline outs beside it; give the output another file name in the .mro")

// checkOutNames refuses a pipeline output published over the outs JSON.
// The outs of a top-level map call lie in a dir per fork, so none is.
func (p *project) checkOutNames() error {
	if len(p.src.Invocation.SplitArgs) > 0 {
		return nil
	}

	outs, err := p.g.Params(p.src.Invocation.Call, types.RoleOut)
	if err != nil {
		return fmt.Errorf("emit: %w", err)
	}

	for _, o := range outs {
		if o.GetOutFilename() == outsJSON {
			return fmt.Errorf("emit: output %s: %w", o.Id, errOutsJSONName)
		}
	}

	return nil
}
