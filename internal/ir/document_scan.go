package ir

import "github.com/compforge/codegraph/pkg/resource"

// DocumentScan records the charged paths of one request. A non-nil entry
// carries immutable frontend facts until admission. A nil entry still counts
// against the read budget even when the facts no longer fit.
// +link=component://docs/resource.md#单文档事实的存储
type DocumentScan struct {
	paths          map[string]*Facts
	slots          int
	availableBytes int64
	sourceBytes    int64
}

var _ resource.Resource = (*DocumentScan)(nil)

func NewDocumentScan(documents int, sourceBytes int64) *DocumentScan {
	return &DocumentScan{paths: make(map[string]*Facts), slots: documents, availableBytes: sourceBytes}
}

func (s *DocumentScan) Len() int { return len(s.paths) }

func (s *DocumentScan) Has(path string) bool {
	_, ok := s.paths[path]
	return ok
}

func (s *DocumentScan) SourceBytes() int64 { return s.sourceBytes }

func (s *DocumentScan) Record(path string, size int64) {
	if !s.Has(path) {
		s.paths[path] = nil
		s.sourceBytes += size
	}
}

func (s *DocumentScan) Facts(path string) *Facts { return s.paths[path] }

// Retain never adds a document to the compilation scope. Overflow leaves
// the reference index intact and permits later extraction from the snapshot.
func (s *DocumentScan) Retain(f Facts) {
	if previous, seen := s.paths[f.Path]; !seen || previous != nil || s.slots == 0 || f.MaterialBytes() > s.availableBytes {
		return
	}
	s.paths[f.Path] = &f
	s.slots--
	s.availableBytes -= f.MaterialBytes()
}

func (s *DocumentScan) admit(path string) {
	if f := s.paths[path]; f != nil {
		s.slots++
		s.availableBytes += f.MaterialBytes()
		s.paths[path] = nil
	}
}

func (s *DocumentScan) Release() { *s = DocumentScan{} }
