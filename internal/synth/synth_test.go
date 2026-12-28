package synth

import (
	"testing"

	"porv/internal/workflow"
)

// Randomized agreement between the memoized search, the local check, the
// enumeration oracle and the ideal-counting oracle on small graphs.
func TestSearchAgreesWithOracles(t *testing.T) {
	cases := 0
	for n := 2; n <= 8; n++ {
		for w := 1; w <= 4 && w <= n; w++ {
			for _, class := range []string{ClassAll, ClassNone, ClassMixed} {
				for seed := int64(0); seed < 6; seed++ {
					c, err := Generate(Spec{N: n, W: w, States: 4, Class: class, Seed: seed*1000 + int64(n*10+w)}, 200)
					if err != nil {
						continue
					}
					cases++
					a, total, ok := workflow.EnumerateOrders(c.Obs, c.DFA, 1_000_000)
					if !ok || float64(a) != c.Accepted || float64(total) != c.Total {
						t.Fatalf(
							"oracles disagree n=%d w=%d %s: enum %d/%d dp %v/%v",
							n,
							w,
							class,
							a,
							total,
							c.Accepted,
							c.Total,
						)
					}
					want := workflow.Incompatible
					if a > 0 {
						want = workflow.Compatible
					}
					if want != c.Label {
						t.Fatalf("label mismatch")
					}
					proj := workflow.NewProjections(c.DFA)
					plain := workflow.Check(c.Obs, c.DFA, workflow.Options{Limits: workflow.DefaultLimits})
					local := workflow.Check(
						c.Obs,
						c.DFA,
						workflow.Options{Limits: workflow.DefaultLimits, LocalCheck: true, Projections: proj},
					)
					if plain.Verdict != want || local.Verdict != want {
						t.Fatalf(
							"n=%d w=%d %s: plain %v local %v want %v",
							n,
							w,
							class,
							plain.Verdict,
							local.Verdict,
							want,
						)
					}
					if plain.Verdict == workflow.Compatible {
						word := []int{}
						index := map[string]int{}
						for i, nd := range c.Obs.Nodes {
							index[nd.ID] = i
						}
						for _, id := range plain.Witness {
							word = append(word, c.Obs.Nodes[index[id]].Symbol)
						}
						if !c.DFA.Accepts(word) {
							t.Fatalf("witness rejected")
						}
					}
					if mt := workflow.Multitrace(c.Obs, c.DFA, workflow.DefaultLimits); want == workflow.Compatible &&
						mt.Verdict != workflow.Compatible {
						t.Fatalf("multitrace must accept whatever the main verifier accepts")
					}
					topo := workflow.Topological(c.Obs, c.DFA)
					if class == ClassAll && topo.Verdict != workflow.Compatible ||
						class == ClassNone && topo.Verdict != workflow.Incompatible {
						t.Fatalf("topological on swap-invariant class %s: %v", class, topo.Verdict)
					}
				}
			}
		}
	}
	if cases < 200 {
		t.Fatalf("only %d cases generated", cases)
	}
}

func TestMainProfileCellsAreFeasible(t *testing.T) {
	for _, n := range []int{4, 8, 12, 16, 20} {
		for _, w := range []int{1, 2, 4} {
			for _, class := range []string{ClassAll, ClassNone, ClassMixed} {
				if w > n || w == 1 && class == ClassMixed {
					continue
				}
				c, err := Generate(Spec{N: n, W: w, States: 8, Class: class, Seed: int64(n*100 + w)}, 2000)
				if err != nil {
					t.Errorf("n=%d w=%d %s: %v", n, w, class, err)
					continue
				}
				r := workflow.Check(
					c.Obs,
					c.DFA,
					workflow.Options{
						Limits:      workflow.DefaultLimits,
						LocalCheck:  true,
						Projections: workflow.NewProjections(c.DFA),
					},
				)
				if r.Verdict != c.Label {
					t.Errorf("n=%d w=%d %s: %v vs %v", n, w, class, r.Verdict, c.Label)
				}
			}
		}
	}
}
