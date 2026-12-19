package ir

import "context"

// MemberDocuments summarizes possible endpoints of named property reads.
// An absent key has no endpoint. An empty path means multiple documents.
// It never chooses a target or supplies binding evidence.
// +link=component://docs/pass.md#成员读取的推导需求
type MemberDocuments map[string]string

func (m MemberDocuments) add(name, path string) {
	if prev, ok := m[name]; ok && prev != path {
		path = ""
	}
	m[name] = path
}

func (m MemberDocuments) MayCross(path, name string) bool {
	owner, ok := m[name]
	return ok && owner != path
}

// Build after namespace membership is complete. Structural shapes and literal
// keys need not have a declaration in the namespace index.
func (x *Index) MemberDocuments(ctx context.Context) (MemberDocuments, error) {
	if x.memberDocuments != nil {
		return x.memberDocuments, nil
	}
	docs := make(MemberDocuments)
	for _, members := range x.members {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for name, targets := range members {
			for _, target := range targets {
				if target.IsDeclaration() {
					docs.add(name, target.Path)
				}
			}
		}
	}
	for path, f := range x.Files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if f.Values == nil {
			continue
		}
		for _, object := range f.Values.Objects {
			for name := range object {
				docs.add(name, path)
			}
		}
		for _, literal := range f.Values.Literals {
			for name := range literal.Fields {
				docs.add(name, path)
			}
		}
	}
	x.memberDocuments = docs
	return docs, nil
}
