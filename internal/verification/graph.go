package verification

import (
	"fmt"
	"sort"
	"unicode/utf16"

	traces "porv/internal/trace"
)

// Less preserves JavaScript's UTF-16 code-unit ordering, including non-ASCII IDs.
func Less(a, b string) bool {
	// UTF-8 lexical ordering agrees with UTF-16 unless a supplementary
	// character is present. Ordinary ASCII event IDs need no allocations.
	supplementary := false
	for i := 0; i < len(a); i++ {
		supplementary = supplementary || a[i] >= 0xf0
	}
	for i := 0; i < len(b); i++ {
		supplementary = supplementary || b[i] >= 0xf0
	}
	if !supplementary {
		return a < b
	}
	aa, bb := utf16.Encode([]rune(a)), utf16.Encode([]rune(b))
	for i := 0; i < len(aa) && i < len(bb); i++ {
		if aa[i] != bb[i] {
			return aa[i] < bb[i]
		}
	}
	return len(aa) < len(bb)
}
func sortStrings(s []string) { sort.Slice(s, func(i, j int) bool { return Less(s[i], s[j]) }) }
func uniqueSorted(s []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range s {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sortStrings(out)
	return out
}

type CausalGraph struct {
	Forward, Backward map[string][]string
	Issues            []string
}

func NewCausalGraph(events []traces.Event) *CausalGraph {
	g := &CausalGraph{map[string][]string{}, map[string][]string{}, []string{}}
	for _, e := range events {
		g.Forward[e.ID] = []string{}
		g.Backward[e.ID] = []string{}
	}
	for _, e := range events {
		seen := map[string]bool{}
		for _, from := range e.Predecessors {
			if _, ok := g.Forward[from]; !ok {
				g.Issues = append(g.Issues, fmt.Sprintf("Unresolved causal reference %s -> %s", from, e.ID))
			} else if !seen[from] {
				seen[from] = true
				g.Forward[from] = append(g.Forward[from], e.ID)
				g.Backward[e.ID] = append(g.Backward[e.ID], from)
			}
		}
	}
	sortStrings(g.Issues)
	return g
}

func (g *CausalGraph) Reaches(from, to string) bool {
	seen := map[string]bool{from: true}
	queue := []string{from}
	for i := 0; i < len(queue); i++ {
		for _, next := range g.Forward[queue[i]] {
			if next == to {
				return true
			}
			if !seen[next] {
				seen[next] = true
				queue = append(queue, next)
			}
		}
	}
	return false
}

func (g *CausalGraph) HasCycle() bool {
	degree := map[string]int{}
	queue := []string{}
	for id, p := range g.Backward {
		degree[id] = len(p)
		if len(p) == 0 {
			queue = append(queue, id)
		}
	}
	for i := 0; i < len(queue); i++ {
		for _, next := range g.Forward[queue[i]] {
			degree[next]--
			if degree[next] == 0 {
				queue = append(queue, next)
			}
		}
	}
	return len(queue) != len(degree)
}

func (g *CausalGraph) ShortestBackwardPath(id string) []string {
	queue := []string{id}
	toward := map[string]string{}
	seen := map[string]bool{id: true}
	for i := 0; i < len(queue); i++ {
		current := queue[i]
		parents := append([]string{}, g.Backward[current]...)
		sortStrings(parents)
		if len(parents) == 0 {
			path := []string{current}
			for {
				next, ok := toward[path[len(path)-1]]
				if !ok {
					break
				}
				path = append(path, next)
			}
			return path
		}
		for _, p := range parents {
			if !seen[p] {
				seen[p] = true
				toward[p] = current
				queue = append(queue, p)
			}
		}
	}
	return []string{id}
}
