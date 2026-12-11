package gobspect_test

import (
	"testing"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/internal/valuegen"
	"github.com/stretchr/testify/require"
)

// allComparers lists every combination of Comparer settings.
var allComparers = []gobspect.Comparer{
	{},
	{Fold: true},
	{IgnoreInterfaceTypeName: true},
	{Fold: true, IgnoreInterfaceTypeName: true},
}

// TestComparerProperties checks the Comparer contract over random values
// built to hit its edges (see internal/valuegen): Compare is a total order
// (reflexive, antisymmetric, transitive), Equal is exactly Compare == 0, and
// Key is exactly Equal. The sweep found 820 transitivity violations in 400
// values of the previous implementation.
func TestComparerProperties(t *testing.T) {
	t.Parallel()
	for seed := range uint64(4) {
		vals := valuegen.New(seed).Values(220)
		for _, c := range allComparers {
			n := len(vals)
			sign := make([][]int8, n)
			keys := make([]string, n)
			for i := range n {
				keys[i] = c.Key(vals[i])
				sign[i] = make([]int8, n)
				for j := range n {
					sign[i][j] = int8(cmpSign(c.Compare(vals[i], vals[j])))
				}
			}
			for i := range n {
				require.Zero(t, sign[i][i], "reflexive under %+v: %#v", c, vals[i])
				for j := range n {
					a, b := vals[i], vals[j]
					require.Equal(t, sign[i][j], -sign[j][i], "antisymmetric under %+v:\n%#v\n%#v", c, a, b)
					eq := c.Equal(a, b)
					require.Equal(t, sign[i][j] == 0, eq, "Equal agrees with Compare under %+v:\n%#v\n%#v", c, a, b)
					require.Equal(t, keys[i] == keys[j], eq, "Key agrees with Equal under %+v:\n%#v\n%#v", c, a, b)
				}
			}
			for i := range n {
				for j := range n {
					if sign[i][j] > 0 {
						continue
					}
					for k := range n {
						if sign[j][k] > 0 {
							continue
						}
						// i <= j <= k, so i <= k, strictly if either step is.
						want := min(sign[i][j], sign[j][k])
						if sign[i][k] > want {
							t.Fatalf("not transitive under %+v:\n%#v\n%#v\n%#v", c, vals[i], vals[j], vals[k])
						}
					}
				}
			}
		}
	}
}

func cmpSign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}
