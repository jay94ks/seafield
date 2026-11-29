// SPDX-License-Identifier: Apache-2.0

package tree

import "encoding/json"

// builtin is the host and path kinds: the tree's own matching, so their
// handler is nil and they take no Config.
type builtin struct{ kind Kind }

func (b builtin) Kind() Kind { return b.kind }

func (b builtin) Compile(config json.RawMessage, _ []ChildRef, exact bool) (Handler, []string, error) {
	if len(config) != 0 && string(config) != "{}" && string(config) != "null" {
		if exact {
			return nil, nil, refuse(CodeConfigUnknown, b.kind.String(), "takes no config")
		}
		return nil, []string{b.kind.String() + " takes no config: ignored"}, nil
	}
	return nil, nil, nil
}

func init() {
	Register(builtin{KindHost})
	Register(builtin{KindPath})
}
