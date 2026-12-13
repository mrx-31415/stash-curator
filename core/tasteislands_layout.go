// Taste map islands: nearest neighbours, Louvain communities and the
// Barnes-Hut t-SNE layout. Every step is deterministic: fixed seeds, ties
// broken by index, and parallel work split so each result is computed by
// exactly one goroutine in a fixed order.
package main

import (
	"math"
	"math/rand"
	"sort"
	"sync"
)

// islandKNN finds each row's K most similar rows (cosine on unit rows).
// Each pair is computed once, in tiles; per-tile top lists are merged with
// ties broken by the lower index, so the result never depends on scheduling.
func islandKNN(dense []float32, sp []islandRow, m, d, K, threads int) ([]int32, []float32) {
	const B = 128
	nb := (m + B - 1) / B
	type tile struct{ bi, bj int }
	var tiles []tile
	for bi := 0; bi < nb; bi++ {
		for bj := bi; bj < nb; bj++ {
			tiles = append(tiles, tile{bi, bj})
		}
	}
	better := func(s float32, j int32, t float32, k int32) bool { return s > t || (s == t && j < k) }
	put := func(L []int32, V []float32, i int, j int32, s float32) {
		base := i * K
		if !better(s, j, V[base+K-1], L[base+K-1]) {
			return
		}
		p := K - 1
		for p > 0 && better(s, j, V[base+p-1], L[base+p-1]) {
			V[base+p], L[base+p] = V[base+p-1], L[base+p-1]
			p--
		}
		V[base+p], L[base+p] = s, j
	}
	workers := min(max(1, threads), 8)
	lists := make([][]int32, workers)
	vals := make([][]float32, workers)
	var wg sync.WaitGroup
	next := make(chan tile, len(tiles))
	for _, t := range tiles {
		next <- t
	}
	close(next)
	for w := 0; w < workers; w++ {
		L := make([]int32, m*K)
		V := make([]float32, m*K)
		for k := range V {
			V[k], L[k] = float32(math.Inf(-1)), math.MaxInt32
		}
		lists[w], vals[w] = L, V
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range next {
				i0, i1 := t.bi*B, min((t.bi+1)*B, m)
				j0, j1 := t.bj*B, min((t.bj+1)*B, m)
				for i := i0; i < i1; i++ {
					xi := dense[i*d : (i+1)*d]
					js := j0
					if t.bi == t.bj {
						js = i + 1
					}
					for j := js; j < j1; j++ {
						var s float32
						r := sp[j]
						for b, c := range r.idx {
							s += xi[c] * r.val[b]
						}
						put(L, V, i, int32(j), s)
						put(L, V, j, int32(i), s)
					}
				}
			}
		}()
	}
	wg.Wait()
	nbr := make([]int32, m*K)
	sim := make([]float32, m*K)
	for k := range sim {
		sim[k], nbr[k] = float32(math.Inf(-1)), math.MaxInt32
	}
	parallelChunks(m, threads, func(start, end int) []struct{} {
		for i := start; i < end; i++ {
			for w := range lists {
				for k := 0; k < K; k++ {
					j := lists[w][i*K+k]
					if j == math.MaxInt32 {
						break
					}
					put(nbr, sim, i, j, vals[w][i*K+k])
				}
			}
		}
		return nil
	})
	return nbr, sim
}

// islandLouvain groups rows into communities of the kNN graph (first G of
// each row's K neighbours, positive similarity, weights of both directions
// summed) by Louvain modularity. Returns per row the island (largest first)
// or -1 for communities too small to be one.
//
// Resolution and minimum size were tuned on a library with 14,000
// well-tagged scenes (resolution 3, 30 scenes: about 60 islands). The same
// resolution cuts a small library into crumbs, so both shrink with the
// square root of the library below that size.
func islandLouvain(nbr []int32, sim []float32, m, K, G int) []int {
	edges := islandGraph(nbr, sim, m, K, G)
	scale := math.Min(1, math.Sqrt(float64(m)/islandTunedScenes))
	return islandCommunities(edges, m, math.Max(islandResolutionFloor, islandResolution*scale), islandMinSizeFor(m))
}

func islandCommunities(edges []louvainEdge, m int, resolution float64, minSize int) []int {
	comm := louvain(m, edges, resolution, rand.New(rand.NewSource(7)))
	return rankIslands(comm, minSize)
}

func islandMinSizeFor(m int) int {
	scale := math.Min(1, math.Sqrt(float64(m)/islandTunedScenes))
	return max(islandMinSizeFloor, int(math.Round(islandMinSize*scale)))
}

// rankIslands numbers groups of at least minSize members by size, largest
// first (ties by group id); members of smaller groups, and -1, become -1.
func rankIslands(groups []int, minSize int) []int {
	size := map[int]int{}
	for _, c := range groups {
		if c >= 0 {
			size[c]++
		}
	}
	var big []int
	for c, s := range size {
		if s >= minSize {
			big = append(big, c)
		}
	}
	sort.Slice(big, func(x, y int) bool {
		if size[big[x]] != size[big[y]] {
			return size[big[x]] > size[big[y]]
		}
		return big[x] < big[y]
	})
	rank := map[int]int{}
	for r, c := range big {
		rank[c] = r
	}
	out := make([]int, len(groups))
	for i, c := range groups {
		if r, ok := rank[c]; ok && c >= 0 {
			out[i] = r
		} else {
			out[i] = -1
		}
	}
	return out
}

// islandMapNeighbours finds each point's k nearest points on the map (2-D),
// nearest first, ties by index, using a grid of about four points a cell.
func islandMapNeighbours(Y []float64, m, k int) [][]int {
	minx, miny, maxx, maxy := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for i := 0; i < m; i++ {
		minx, maxx = math.Min(minx, Y[2*i]), math.Max(maxx, Y[2*i])
		miny, maxy = math.Min(miny, Y[2*i+1]), math.Max(maxy, Y[2*i+1])
	}
	cells := max(1, int(math.Sqrt(float64(m)/4)))
	cw := math.Max((maxx-minx)/float64(cells), (maxy-miny)/float64(cells)) + 1e-9
	grid := map[[2]int][]int{}
	cellOf := func(i int) [2]int {
		return [2]int{int((Y[2*i] - minx) / cw), int((Y[2*i+1] - miny) / cw)}
	}
	for i := 0; i < m; i++ {
		c := cellOf(i)
		grid[c] = append(grid[c], i)
	}
	out := make([][]int, m)
	type cand struct {
		j int
		d float64
	}
	for i := 0; i < m; i++ {
		c := cellOf(i)
		var found []cand
		for ring := 0; ; ring++ {
			for a := c[0] - ring; a <= c[0]+ring; a++ {
				for b := c[1] - ring; b <= c[1]+ring; b++ {
					if max(abs(a-c[0]), abs(b-c[1])) != ring {
						continue
					}
					for _, j := range grid[[2]int{a, b}] {
						if j != i {
							found = append(found, cand{j, math.Hypot(Y[2*i]-Y[2*j], Y[2*i+1]-Y[2*j+1])})
						}
					}
				}
			}
			// Anything outside this ring is at least ring*cw away.
			if len(found) >= min(k, m-1) {
				sort.Slice(found, func(x, y int) bool {
					if found[x].d != found[y].d {
						return found[x].d < found[y].d
					}
					return found[x].j < found[y].j
				})
				if found[min(k, len(found))-1].d <= float64(ring)*cw || ring > cells {
					break
				}
			}
			if ring > cells {
				break
			}
		}
		n := min(k, len(found))
		out[i] = make([]int, n)
		for t := 0; t < n; t++ {
			out[i][t] = found[t].j
		}
	}
	return out
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// islandsOnTheMap makes islands agree with the map: the clustering and the
// layout are separate steps, so a scene can belong to an island it is not
// drawn beside. A scene keeps its island when enough of its nearest scenes
// on the map share it; otherwise it joins the island most of them are on,
// or the open sea.
func islandsOnTheMap(Y []float64, labels []int, m int) []int {
	near := islandMapNeighbours(Y, m, islandMapNeighbourCount)
	out := make([]int, m)
	for i := 0; i < m; i++ {
		count := map[int]int{}
		for _, j := range near[i] {
			count[labels[j]]++
		}
		n := len(near[i])
		if n == 0 || labels[i] >= 0 && float64(count[labels[i]]) >= islandMapKeep*float64(n) {
			out[i] = labels[i]
			continue
		}
		best, bestN := -1, 0
		for c, k := range count {
			if c >= 0 && (k > bestN || k == bestN && c < best) {
				best, bestN = c, k
			}
		}
		if best >= 0 && float64(bestN) >= islandMapJoin*float64(n) {
			out[i] = best
		} else {
			out[i] = -1
		}
	}
	return islandPatches(near, out, m)
}

// islandPatches splits an island drawn as separate patches: its biggest
// patch keeps it, another patch big enough becomes an island of its own,
// and a small stray patch joins what surrounds it (or the open sea).
// Patches are connected groups of same-island map neighbours.
func islandPatches(near [][]int, labels []int, m int) []int {
	minSize := islandMinSizeFor(m)
	patch := make([]int, m)
	for i := range patch {
		patch[i] = -1
	}
	var sizes []int
	var owner []int
	for i := 0; i < m; i++ {
		if labels[i] < 0 || patch[i] >= 0 {
			continue
		}
		id := len(sizes)
		stack := []int{i}
		patch[i] = id
		n := 0
		for len(stack) > 0 {
			u := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			n++
			for _, v := range near[u] {
				if labels[v] == labels[i] && patch[v] < 0 {
					patch[v] = id
					stack = append(stack, v)
				}
			}
		}
		sizes = append(sizes, n)
		owner = append(owner, labels[i])
	}
	biggest := map[int]int{} // island -> its biggest patch
	for p, isl := range owner {
		if b, ok := biggest[isl]; !ok || sizes[p] > sizes[b] {
			biggest[isl] = p
		}
	}
	out := make([]int, m)
	next := len(sizes) // new island ids after every patch id
	newID := map[int]int{}
	for i := 0; i < m; i++ {
		switch p := patch[i]; {
		case p < 0:
			out[i] = -1
		case biggest[owner[p]] == p:
			out[i] = owner[p]
		case sizes[p] >= minSize:
			if _, ok := newID[p]; !ok {
				newID[p] = next + p
			}
			out[i] = newID[p]
		default:
			out[i] = -2 // stray: decided below from its surroundings
		}
	}
	final := append([]int(nil), out...)
	for i := 0; i < m; i++ {
		if out[i] != -2 {
			continue
		}
		count := map[int]int{}
		for _, j := range near[i] {
			if out[j] >= 0 {
				count[out[j]]++
			}
		}
		best, bestN := -1, 0
		for c, k := range count {
			if k > bestN || k == bestN && c < best {
				best, bestN = c, k
			}
		}
		if best >= 0 && float64(bestN) >= islandMapJoin*float64(len(near[i])) {
			final[i] = best
		} else {
			final[i] = -1
		}
	}
	return rankIslands(final, minSize)
}

type louvainEdge struct {
	a, b int
	w    float64
}

// louvain runs the classic two-phase method: move single nodes to the
// neighbouring community with the best modularity gain until nothing moves,
// then merge each community into one node and repeat while modularity
// improves. Returns a community id per original node.
func louvain(n int, edges []louvainEdge, resolution float64, rng *rand.Rand) []int {
	member := make([]int, n) // original node -> current super node
	for i := range member {
		member[i] = i
	}
	type adj struct {
		to int
		w  float64
	}
	for level := 0; level < 32; level++ {
		nbrs := make([][]adj, n)
		self := make([]float64, n)
		deg := make([]float64, n)
		total := 0.0
		for _, e := range edges {
			total += e.w
			if e.a == e.b {
				self[e.a] += e.w
				deg[e.a] += 2 * e.w
				continue
			}
			nbrs[e.a] = append(nbrs[e.a], adj{e.b, e.w})
			nbrs[e.b] = append(nbrs[e.b], adj{e.a, e.w})
			deg[e.a] += e.w
			deg[e.b] += e.w
		}
		if total == 0 {
			break
		}
		m2 := 2 * total
		comm := make([]int, n)
		tot := make([]float64, n)
		for i := 0; i < n; i++ {
			comm[i] = i
			tot[i] = deg[i]
		}
		order := rng.Perm(n)
		moved := false
		link := make([]float64, n)
		var touched []int
		for improved := true; improved; {
			improved = false
			for _, u := range order {
				own := comm[u]
				touched = touched[:0]
				for _, e := range nbrs[u] {
					c := comm[e.to]
					if link[c] == 0 {
						touched = append(touched, c)
					}
					link[c] += e.w
				}
				tot[own] -= deg[u]
				bestC := own
				bestGain := link[own] - resolution*tot[own]*deg[u]/m2
				sort.Ints(touched)
				for _, c := range touched {
					gain := link[c] - resolution*tot[c]*deg[u]/m2
					if gain > bestGain+1e-12 {
						bestC, bestGain = c, gain
					}
				}
				tot[bestC] += deg[u]
				if bestC != own {
					comm[u] = bestC
					improved, moved = true, true
				}
				for _, c := range touched {
					link[c] = 0
				}
				link[own] = 0
			}
		}
		if !moved {
			break
		}
		// Merge communities into super nodes, numbered by first appearance.
		renum := map[int]int{}
		for i := 0; i < n; i++ {
			if _, ok := renum[comm[i]]; !ok {
				renum[comm[i]] = len(renum)
			}
		}
		for i := range member {
			member[i] = renum[comm[member[i]]]
		}
		merged := map[[2]int]float64{}
		for i := 0; i < n; i++ {
			if self[i] > 0 {
				merged[[2]int{renum[comm[i]], renum[comm[i]]}] += self[i]
			}
		}
		for _, e := range edges {
			if e.a == e.b {
				continue
			}
			a, b := renum[comm[e.a]], renum[comm[e.b]]
			if a > b {
				a, b = b, a
			}
			merged[[2]int{a, b}] += e.w
		}
		edges = edges[:0]
		for k, w := range merged {
			edges = append(edges, louvainEdge{k[0], k[1], w})
		}
		sort.Slice(edges, func(x, y int) bool {
			if edges[x].a != edges[y].a {
				return edges[x].a < edges[y].a
			}
			return edges[x].b < edges[y].b
		})
		n = len(renum)
	}
	return member
}

// islandTSNE lays rows out in 2-D: perplexity-calibrated affinities over the
// K neighbours, PCA start, early exaggeration, Barnes-Hut repulsion.
func islandTSNE(dense []float32, m, d int, nbr []int32, sim []float32, K, threads int) []float64 {
	const (
		iters = 300
		exag  = 100
		theta = 0.8
	)
	P := make([]float64, m*K)
	logU := math.Log(islandPerplexity)
	parallelChunks(m, threads, func(start, end int) []struct{} {
		ds := make([]float64, K)
		for i := start; i < end; i++ {
			// Distances above the closest neighbour, so equal distances
			// can't underflow every weight to zero.
			for k := 0; k < K; k++ {
				ds[k] = float64(sim[i*K]) - float64(sim[i*K+k])
			}
			beta, bmin, bmax := 1.0, 0.0, math.Inf(1)
			for it := 0; it < 64; it++ {
				sum, hs := 0.0, 0.0
				for k := 0; k < K; k++ {
					p := math.Exp(-beta * ds[k])
					P[i*K+k] = p
					sum += p
					hs += beta * ds[k] * p
				}
				H := math.Log(sum) + hs/sum
				for k := 0; k < K; k++ {
					P[i*K+k] /= sum
				}
				if math.Abs(H-logU) < 1e-5 {
					break
				}
				if H > logU {
					bmin = beta
					if math.IsInf(bmax, 1) {
						beta *= 2
					} else {
						beta = (beta + bmax) / 2
					}
				} else {
					bmax = beta
					beta = (beta + bmin) / 2
				}
			}
		}
		return nil
	})
	// Symmetric P, normalised, as a sorted edge list.
	type edge struct {
		i, j int32
		p    float64
	}
	raw := make([]edge, 0, m*K)
	for i := 0; i < m; i++ {
		for k := 0; k < K; k++ {
			j := nbr[i*K+k]
			a, b := int32(i), j
			if a > b {
				a, b = b, a
			}
			raw = append(raw, edge{a, b, P[i*K+k]})
		}
	}
	sort.Slice(raw, func(x, y int) bool {
		if raw[x].i != raw[y].i {
			return raw[x].i < raw[y].i
		}
		if raw[x].j != raw[y].j {
			return raw[x].j < raw[y].j
		}
		return raw[x].p < raw[y].p
	})
	var edges []edge
	tot := 0.0
	for _, e := range raw {
		if len(edges) > 0 && edges[len(edges)-1].i == e.i && edges[len(edges)-1].j == e.j {
			edges[len(edges)-1].p += e.p
		} else {
			edges = append(edges, e)
		}
		tot += e.p
	}
	adjStart := make([]int32, m+1)
	for _, e := range edges {
		adjStart[e.i+1]++
		adjStart[e.j+1]++
	}
	for i := 0; i < m; i++ {
		adjStart[i+1] += adjStart[i]
	}
	adjJ := make([]int32, adjStart[m])
	adjP := make([]float64, adjStart[m])
	fill := append([]int32(nil), adjStart[:m]...)
	for _, e := range edges {
		p := e.p / tot
		adjJ[fill[e.i]], adjP[fill[e.i]] = e.j, p
		fill[e.i]++
		adjJ[fill[e.j]], adjP[fill[e.j]] = e.i, p
		fill[e.j]++
	}
	Y := islandPCAInit(dense, m, d)
	upd := make([]float64, 2*m)
	gains := make([]float64, 2*m)
	for k := range gains {
		gains[k] = 1
	}
	grad := make([]float64, 2*m)
	rep := make([]float64, 2*m)
	zs := make([]float64, m)
	lr := math.Max(200, float64(m)/12)
	th2 := float32(theta * theta)
	var ft bhFlat
	tr := &bhTree{nodes: make([]bhNode, 0, 4*m)}
	for it := 0; it < iters; it++ {
		ex, mom := 1.0, 0.8
		if it < exag {
			ex, mom = 12, 0.5
		}
		minx, miny, maxx, maxy := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
		for i := 0; i < m; i++ {
			minx, maxx = math.Min(minx, Y[2*i]), math.Max(maxx, Y[2*i])
			miny, maxy = math.Min(miny, Y[2*i+1]), math.Max(maxy, Y[2*i+1])
		}
		half := math.Max(maxx-minx, maxy-miny)/2 + 1e-9
		tr.y, tr.nodes = Y, tr.nodes[:0]
		tr.newNode((minx+maxx)/2, (miny+maxy)/2, half)
		for i := 0; i < m; i++ {
			tr.insert(0, int32(i), 0)
		}
		tr.flatten(&ft)
		parallelChunks(m, threads, func(start, end int) []struct{} {
			for i := start; i < end; i++ {
				fx, fy, z := ft.repulse(float32(Y[2*i]), float32(Y[2*i+1]), th2)
				rep[2*i], rep[2*i+1], zs[i] = float64(fx), float64(fy), float64(z)
			}
			return nil
		})
		Z := 0.0
		for _, z := range zs {
			Z += z
		}
		parallelChunks(m, threads, func(start, end int) []struct{} {
			for i := start; i < end; i++ {
				ax, ay := 0.0, 0.0
				for k := adjStart[i]; k < adjStart[i+1]; k++ {
					j := adjJ[k]
					dx, dy := Y[2*i]-Y[2*j], Y[2*i+1]-Y[2*j+1]
					q := 1 / (1 + dx*dx + dy*dy)
					ax += ex * adjP[k] * q * dx
					ay += ex * adjP[k] * q * dy
				}
				grad[2*i] = 4 * (ax - rep[2*i]/Z)
				grad[2*i+1] = 4 * (ay - rep[2*i+1]/Z)
			}
			return nil
		})
		for k := range Y {
			if (grad[k] > 0) != (upd[k] > 0) {
				gains[k] += 0.2
			} else {
				gains[k] *= 0.8
			}
			if gains[k] < 0.01 {
				gains[k] = 0.01
			}
			upd[k] = mom*upd[k] - lr*gains[k]*grad[k]
			Y[k] += upd[k]
		}
	}
	return Y
}

// islandPCAInit starts the layout on the top two principal directions
// (power iteration), scaled so the first has standard deviation 1e-4.
func islandPCAInit(X []float32, m, d int) []float64 {
	rng := rand.New(rand.NewSource(7))
	mean := make([]float64, d)
	for i := 0; i < m; i++ {
		for k := 0; k < d; k++ {
			mean[k] += float64(X[i*d+k]) / float64(m)
		}
	}
	var comps [][]float64
	for c := 0; c < 2; c++ {
		v := make([]float64, d)
		for k := range v {
			v[k] = rng.NormFloat64()
		}
		for it := 0; it < 50; it++ {
			w := make([]float64, d)
			for i := 0; i < m; i++ {
				s := 0.0
				for k := 0; k < d; k++ {
					s += (float64(X[i*d+k]) - mean[k]) * v[k]
				}
				for k := 0; k < d; k++ {
					w[k] += s * (float64(X[i*d+k]) - mean[k])
				}
			}
			for _, u := range comps {
				dot := 0.0
				for k := range w {
					dot += w[k] * u[k]
				}
				for k := range w {
					w[k] -= dot * u[k]
				}
			}
			norm := 0.0
			for _, x := range w {
				norm += x * x
			}
			norm = math.Sqrt(norm)
			if norm == 0 {
				break
			}
			for k := range w {
				v[k] = w[k] / norm
			}
		}
		comps = append(comps, v)
	}
	Y := make([]float64, 2*m)
	sd := 0.0
	for i := 0; i < m; i++ {
		for c := 0; c < 2; c++ {
			s := 0.0
			for k := 0; k < d; k++ {
				s += (float64(X[i*d+k]) - mean[k]) * comps[c][k]
			}
			Y[2*i+c] = s
		}
		sd += Y[2*i] * Y[2*i]
	}
	sd = math.Sqrt(sd / float64(m))
	if sd == 0 {
		for k := range Y {
			Y[k] = rng.NormFloat64() * 1e-4
		}
		return Y
	}
	for k := range Y {
		Y[k] = Y[k] / sd * 1e-4
	}
	return Y
}

// ---- Barnes-Hut quadtree ----

type bhNode struct {
	cx, cy, half float64
	mx, my       float64
	count        int
	child        [4]int32
	point        int32
}

type bhTree struct {
	nodes []bhNode
	y     []float64
}

func (t *bhTree) newNode(cx, cy, half float64) int32 {
	t.nodes = append(t.nodes, bhNode{cx: cx, cy: cy, half: half, child: [4]int32{-1, -1, -1, -1}, point: -1})
	return int32(len(t.nodes) - 1)
}

func (t *bhTree) quad(n int32, x, y float64) int {
	q := 0
	if x > t.nodes[n].cx {
		q |= 1
	}
	if y > t.nodes[n].cy {
		q |= 2
	}
	return q
}

func (t *bhTree) childFor(n int32, q int) int32 {
	if c := t.nodes[n].child[q]; c >= 0 {
		return c
	}
	h := t.nodes[n].half / 2
	cx, cy := t.nodes[n].cx-h, t.nodes[n].cy-h
	if q&1 != 0 {
		cx += 2 * h
	}
	if q&2 != 0 {
		cy += 2 * h
	}
	c := t.newNode(cx, cy, h)
	t.nodes[n].child[q] = c
	return c
}

func (t *bhTree) insert(n int32, p int32, depth int) {
	x, y := t.y[2*p], t.y[2*p+1]
	for {
		nd := &t.nodes[n]
		nd.mx = (nd.mx*float64(nd.count) + x) / float64(nd.count+1)
		nd.my = (nd.my*float64(nd.count) + y) / float64(nd.count+1)
		nd.count++
		if nd.count == 1 {
			nd.point = p
			return
		}
		if nd.point >= 0 && (depth >= 40 || (t.y[2*nd.point] == x && t.y[2*nd.point+1] == y)) {
			return // same spot: stack it in this leaf
		}
		if nd.point >= 0 {
			old := nd.point
			nd.point = -1
			ox, oy := t.y[2*old], t.y[2*old+1]
			c := t.childFor(n, t.quad(n, ox, oy))
			t.nodes[c].mx, t.nodes[c].my, t.nodes[c].count, t.nodes[c].point = ox, oy, 1, old
		}
		if depth >= 40 {
			return
		}
		n = t.childFor(n, t.quad(n, x, y))
		depth++
	}
}

// bhFlat is the tree in compact arrays, a node's children stored together.
type bhFlat struct {
	mx, my, w2, cnt []float32
	first           []int32
	nkids           []uint8
}

func (t *bhTree) flatten(f *bhFlat) {
	f.mx, f.my, f.w2, f.cnt, f.first, f.nkids = f.mx[:0], f.my[:0], f.w2[:0], f.cnt[:0], f.first[:0], f.nkids[:0]
	push := func(n int32) {
		nd := &t.nodes[n]
		w := 2 * nd.half
		f.mx = append(f.mx, float32(nd.mx))
		f.my = append(f.my, float32(nd.my))
		f.w2 = append(f.w2, float32(w*w))
		f.cnt = append(f.cnt, float32(nd.count))
		f.first = append(f.first, -1)
		f.nkids = append(f.nkids, 0)
	}
	push(0)
	queue := []int32{0}
	var kids []int32
	for qi := 0; qi < len(queue); qi++ {
		n := queue[qi]
		kids = kids[:0]
		for _, c := range t.nodes[n].child {
			if c >= 0 && t.nodes[c].count > 0 {
				kids = append(kids, c)
			}
		}
		if len(kids) == 0 {
			continue
		}
		f.first[qi] = int32(len(f.mx))
		f.nkids[qi] = uint8(len(kids))
		for _, c := range kids {
			push(c)
			queue = append(queue, c)
		}
	}
}

func (f *bhFlat) repulse(xi, yi, theta2 float32) (fx, fy, z float32) {
	var stack [256]int32
	sp := 1
	for sp > 0 {
		sp--
		n := stack[sp]
		dx, dy := xi-f.mx[n], yi-f.my[n]
		d2 := dx*dx + dy*dy
		first := f.first[n]
		if first < 0 || f.w2[n] < theta2*d2 {
			cnt := f.cnt[n]
			if first < 0 && d2 == 0 {
				cnt-- // the point itself
				if cnt <= 0 {
					continue
				}
			}
			q := 1 / (1 + d2)
			cq := cnt * q
			z += cq
			fx += cq * q * dx
			fy += cq * q * dy
			continue
		}
		for c := first; c < first+int32(f.nkids[n]); c++ {
			stack[sp] = c
			sp++
		}
	}
	return
}

// islandGraph is the nearest-neighbour graph Louvain runs on: each row's G
// closest neighbours with positive similarity, both directions summed, in a
// fixed order.
func islandGraph(nbr []int32, sim []float32, m, K, G int) []louvainEdge {
	type key struct{ a, b int32 }
	weights := map[key]float64{}
	for i := 0; i < m; i++ {
		for k := 0; k < G; k++ {
			j, w := nbr[i*K+k], sim[i*K+k]
			if w <= 0 || j == math.MaxInt32 {
				continue
			}
			a, b := int32(i), j
			if a > b {
				a, b = b, a
			}
			weights[key{a, b}] += float64(w)
		}
	}
	edges := make([]louvainEdge, 0, len(weights))
	for k, w := range weights {
		edges = append(edges, louvainEdge{int(k.a), int(k.b), w})
	}
	sort.Slice(edges, func(x, y int) bool {
		if edges[x].a != edges[y].a {
			return edges[x].a < edges[y].a
		}
		return edges[x].b < edges[y].b
	})
	return edges
}

// islandsByTags brings back scenes the map check left in the open sea though
// their tags put them on an island: the layout drew them, often a whole clump
// of them, away from the rest of it. A sea scene joins the island its
// grouping gave it when nearly all of its most alike scenes by tags (the
// first G of each row's K neighbours) are on that island or were grouped
// there too, and is redrawn among those on it. grouped holds the labels
// before the map check, labels after; an island's grouped label is the one
// most of its scenes had.
func islandsByTags(Y []float64, grouped, labels []int, nbr []int32, sim []float32, m, K, G int) []int {
	votes := map[int]map[int]int{}
	for i := 0; i < m; i++ {
		if grouped[i] >= 0 && labels[i] >= 0 {
			if votes[grouped[i]] == nil {
				votes[grouped[i]] = map[int]int{}
			}
			votes[grouped[i]][labels[i]]++
		}
	}
	island := map[int]int{} // grouped label -> island now
	for g, v := range votes {
		best, bestN := -1, 0
		for c, n := range v {
			if n > bestN || n == bestN && c < best {
				best, bestN = c, n
			}
		}
		island[g] = best
	}
	out := append([]int(nil), labels...)
	for i := 0; i < m; i++ {
		if labels[i] >= 0 || grouped[i] < 0 {
			continue
		}
		target, ok := island[grouped[i]]
		if !ok {
			continue
		}
		agree, on := 0, 0
		x, y := 0.0, 0.0
		for k := 0; k < G; k++ {
			j := nbr[i*K+k]
			if j == math.MaxInt32 || sim[i*K+k] <= 0 {
				break
			}
			switch {
			case labels[j] == target:
				agree++
				on++
				x += Y[2*j]
				y += Y[2*j+1]
			case labels[j] < 0 && grouped[j] == grouped[i]:
				agree++
			}
		}
		if on < 3 || float64(agree) < islandTagAgree*float64(G) {
			continue
		}
		out[i] = target
		jr := rand.New(rand.NewSource(int64(i)))
		Y[2*i] = x/float64(on) + jr.NormFloat64()*0.25
		Y[2*i+1] = y/float64(on) + jr.NormFloat64()*0.25
	}
	return out
}
