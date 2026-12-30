package community

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/compforge/codegraph/pkg"
)

// Cancel at a solver checkpoint without timing the test against a goroutine.
type cancelAfterReads struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (c *cancelAfterReads) Err() error {
	if c.remaining == 0 {
		c.cancel()
	}
	c.remaining--
	return c.Context.Err()
}

// +case=Cancellation during projection or a local-moving shuffle must
// unwind the synchronous solve without publishing partial labels.
func TestLeidenCancellation(t *testing.T) {
	g := unitProjection([][]int{{1, 2}, {0, 2}, {0, 1}})
	for _, reads := range []int{0, len(g.adj)} {
		ctx, cancel := context.WithCancel(t.Context())
		c := &cancelAfterReads{ctx, cancel, reads}
		labels, err := leidenLabels(c, g)
		cancel()
		if labels != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("after %d reads: labels=%v err=%v", reads, labels, err)
		}
	}
}

// Keep topology fixed while varying only the ratio of strong to weak links.
func BenchmarkLeidenWeights(b *testing.B) {
	const n = 2000
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("id%05d", i)
	}
	for _, ratio := range []int{4, 256} {
		b.Run(fmt.Sprintf("ratio%d", ratio), func(b *testing.B) {
			var links []pkg.CommunityLink
			for i := range ids {
				for _, jump := range []int{1, 2, 13} {
					w := 1
					if jump == 1 {
						w = ratio
					}
					links = append(links, pkg.CommunityLink{Source: ids[i], Target: ids[(i+jump)%n], Weight: float64(w)})
				}
			}
			g, err := project(b.Context(), ids, links)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := leidenLabels(b.Context(), g); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
