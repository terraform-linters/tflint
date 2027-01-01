package tflint

import (
	"slices"

	hcl "github.com/hashicorp/hcl/v2"
)

type moduleVariable struct {
	Root      bool
	Parents   []*moduleVariable
	Callers   []*moduleVariable
	DeclRange hcl.Range
	// Source is the file that DeclRange refers to, as it was when the runner was built.
	Source []byte
}

func (m *moduleVariable) roots() []*moduleVariable {
	if m.Root {
		root := *m
		root.Callers = slices.Clone(m.Callers)
		return []*moduleVariable{&root}
	}

	ret := []*moduleVariable{}
	for _, parent := range m.Parents {
		for _, parentRoot := range parent.roots() {
			parentRoot.Callers = append(parentRoot.Callers, m)
			ret = append(ret, parentRoot)
		}
	}
	return ret
}

func (m *moduleVariable) callers() []hcl.Range {
	ret := make([]hcl.Range, len(m.Callers)+1)
	ret[0] = m.DeclRange

	for idx, caller := range m.Callers {
		ret[idx+1] = caller.DeclRange
	}
	return ret
}
