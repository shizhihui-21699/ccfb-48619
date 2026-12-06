// Package reconstruct 依据出入口锚点与沿途门架识别记录，在路网中还原
// 最可能的行驶路径，并在多条候选之间给出裁决策略。
//
// 还原方法（对三十来个门架的稀疏高速网足够且可解释）：
//  1. 锚点序列 = [入口站] + 有序门架记录 + [出口站]；
//  2. 对每对相邻锚点枚举全部简单路径（DFS，带上限），做笛卡尔拼接，
//     得到满足「观测门架按序出现」的全部候选完整路径；
//  3. 漏读似然评分：路径上每个门架按其识别概率计入 log(p)（读到）
//     或 log(1-p)（漏读），再加一个很小的长度先验（偏好短途）；
//  4. 用 softmax 给出首选置信度，并用业主分账差异衡量「清分影响」；
//  5. 由 Policy 决定：高置信直接采用；模糊时按 hybrid/suspend/estimate 处理。
package reconstruct

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"tollclear/graph"
	"tollclear/model"
)

const (
	// DefaultReadProb 门架识别概率缺省值（漏读率约 10%）。
	DefaultReadProb = 0.9
	// LengthPriorPerKM 每公里的路径先验惩罚（log 概率尺度），仅作并列时的短途偏好。
	LengthPriorPerKM = 0.02
	// MaxGapPaths 单个锚点区间最多枚举的简单路径数。
	MaxGapPaths = 64
	// MaxGapNodes 单段路径最大节点数。
	MaxGapNodes = 24
	// MaxCandidates 一笔通行最多保留的拼接候选数。
	MaxCandidates = 512
)

// Mode 是拿不准路径时的处置模式。
type Mode string

const (
	// ModeHybrid（默认，本服务的决策）：
	// 高置信还原直接清分；多路径模糊时按法定「最小费额」兜底清分并打标，
	// 凭证可走差异调整；只有无法构造合法路径等硬异常才挂起。
	ModeHybrid Mode = "hybrid"
	// ModeSuspend：只要置信度/分账差异超阈值，一律挂起人工裁决。
	ModeSuspend Mode = "suspend"
	// ModeEstimate：始终采用评分最高的估计路径先清分（低置信打标），不挂起。
	ModeEstimate Mode = "estimate"
)

// Policy 裁决阈值与模式。
type Policy struct {
	Mode                Mode
	ConfidenceThreshold float64 // 首选 softmax 置信度低于此值视为模糊
	DivergenceThreshold float64 // 前两名业主分账差异（0..1）高于此值视为模糊
}

// DefaultPolicy 返回推荐的混合策略。
func DefaultPolicy() Policy {
	return Policy{
		Mode:                ModeHybrid,
		ConfidenceThreshold: 0.70,
		DivergenceThreshold: 0.20,
	}
}

// Candidate 是一条候选行驶路径及其评分/报价。
type Candidate struct {
	Path       model.Path
	Score      float64
	ReadHits   int
	ReadMisses int
	Quote      *model.TollQuote
}

// AnchorError 表示锚点（出入口/门架记录）本身无法在拓扑中成立。
type AnchorError struct {
	ID     string
	Reason string
}

func (e *AnchorError) Error() string {
	return fmt.Sprintf("锚点 %s 无效: %s", e.ID, e.Reason)
}

// Generate 生成并评分全部候选路径，结果按 Score 降序。
func Generate(g *graph.Graph, entry, exit string, reads []model.GantryRead) ([]*Candidate, error) {
	if _, ok := g.Node(entry); !ok {
		return nil, &AnchorError{ID: entry, Reason: "入口站点不在路网拓扑中"}
	}
	if _, ok := g.Node(exit); !ok {
		return nil, &AnchorError{ID: exit, Reason: "出口站点不在路网拓扑中"}
	}

	obs := make([]string, 0, len(reads))
	obsSet := make(map[string]bool, len(reads))
	for _, r := range reads {
		n, ok := g.Node(r.GantryID)
		if !ok {
			return nil, &AnchorError{ID: r.GantryID, Reason: "门架记录编号不在路网拓扑中（疑似错误上报/未建档门架）"}
		}
		if n.Type != model.NodeGantry {
			return nil, &AnchorError{ID: r.GantryID, Reason: "该记录点不是门架节点"}
		}
		if !obsSet[r.GantryID] {
			obsSet[r.GantryID] = true
			obs = append(obs, r.GantryID)
		}
	}

	anchors := make([]string, 0, len(obs)+2)
	anchors = append(anchors, entry)
	anchors = append(anchors, obs...)
	anchors = append(anchors, exit)
	// 去掉相邻重复锚点（同一门架重复上报等）。
	dedup := anchors[:0]
	for _, id := range anchors {
		if len(dedup) == 0 || dedup[len(dedup)-1] != id {
			dedup = append(dedup, id)
		}
	}
	anchors = dedup

	// 每个相邻锚点对枚举简单路径。
	type gap struct {
		a, b  string
		paths [][]string
	}
	gaps := make([]gap, 0, len(anchors)-1)
	for i := 0; i+1 < len(anchors); i++ {
		paths := g.SimplePaths(anchors[i], anchors[i+1], graph.EnumOptions{
			MaxPaths: MaxGapPaths, MaxNodes: MaxGapNodes,
		})
		if len(paths) == 0 {
			return nil, fmt.Errorf("锚点区间 %s -> %s 在路网中不可达", anchors[i], anchors[i+1])
		}
		gaps = append(gaps, gap{a: anchors[i], b: anchors[i+1], paths: paths})
	}

	// 笛卡尔拼接，带候选上限。
	var combos [][]string
	var combine func(gi int, cur []string)
	combine = func(gi int, cur []string) {
		if len(combos) >= MaxCandidates {
			return
		}
		if gi == len(gaps) {
			combos = append(combos, append([]string(nil), cur...))
			return
		}
		for _, p := range gaps[gi].paths {
			var merged []string
			if gi == 0 {
				merged = append([]string(nil), p...)
			} else {
				merged = make([]string, 0, len(cur)+len(p)-1)
				merged = append(merged, cur...)
				merged = append(merged, p[1:]...)
			}
			combine(gi+1, merged)
			if len(combos) >= MaxCandidates {
				return
			}
		}
	}
	combine(0, nil)

	cands := make([]*Candidate, 0, len(combos))
	seenKey := make(map[string]bool, len(combos))
	for _, nodes := range combos {
		if hasDuplicateNode(nodes) {
			// 跨锚点区间拼接出重复节点（例如绕回入口），不是合法的单次行驶路径。
			continue
		}
		key := strings.Join(nodes, ">")
		if seenKey[key] {
			continue
		}
		seenKey[key] = true
		p, err := g.PathFromNodes(nodes)
		if err != nil {
			continue
		}
		score, hits, misses := scorePath(g, p, obsSet)
		cands = append(cands, &Candidate{
			Path: p, Score: score, ReadHits: hits, ReadMisses: misses,
		})
	}
	if len(cands) == 0 {
		return nil, fmt.Errorf("锚点记录无法拼出任何合法行驶路径")
	}

	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].Score != cands[j].Score {
			return cands[i].Score > cands[j].Score
		}
		return g.PathLengthM(cands[i].Path) < g.PathLengthM(cands[j].Path)
	})
	return cands, nil
}

// PlausibleRivalWeight 是「有竞争力的对手候选」的最小 softmax 权重。
// 评分极低的绕路候选即使分账完全不同，也不应影响裁决（它在概率上可忽略）。
const PlausibleRivalWeight = 0.10

// Selection 是策略裁决结果。
type Selection struct {
	Candidate     *Candidate
	Decision      model.Decision // 采用的裁决类型；挂起时为空
	SuspendReason string
	Confidence    float64
	Ambiguous     bool
}

// Select 按 Policy 从已评分（且已报价）的候选中选择路径。
func Select(p Policy, cands []*Candidate) Selection {
	if len(cands) == 0 {
		return Selection{SuspendReason: "no_candidate_path"}
	}
	if p.ConfidenceThreshold <= 0 {
		p.ConfidenceThreshold = DefaultPolicy().ConfidenceThreshold
	}
	if p.DivergenceThreshold <= 0 {
		p.DivergenceThreshold = DefaultPolicy().DivergenceThreshold
	}

	scores := make([]float64, len(cands))
	for i, c := range cands {
		scores[i] = c.Score
	}
	weights := softmaxWeights(scores)
	bestIdx := 0
	for i := 1; i < len(weights); i++ {
		if weights[i] > weights[bestIdx] {
			bestIdx = i
		}
	}
	conf := weights[bestIdx]

	// 只与权重足够大的真实对手比较业主分账差异。
	rivalDiv := 0.0
	hasPlausibleRival := false
	for i, c := range cands {
		if i == bestIdx || weights[i] < PlausibleRivalWeight {
			continue
		}
		if cands[bestIdx].Quote != nil && c.Quote != nil {
			if d := AllocationDivergence(cands[bestIdx].Quote.Allocations, c.Quote.Allocations); d > rivalDiv {
				rivalDiv = d
			}
			hasPlausibleRival = true
		}
	}
	ambiguous := conf < p.ConfidenceThreshold ||
		(hasPlausibleRival && rivalDiv > p.DivergenceThreshold)

	switch p.Mode {
	case ModeSuspend:
		if ambiguous {
			return Selection{
				Ambiguous:  true,
				Confidence: conf,
				SuspendReason: fmt.Sprintf(
					"路径候选不确定（首选置信度 %.2f < %.2f，可信对手分账差异 %.2f > %.2f），挂起人工裁决",
					conf, p.ConfidenceThreshold, rivalDiv, p.DivergenceThreshold),
			}
		}
		return Selection{Candidate: cands[bestIdx], Decision: model.DecisionReconstruct, Confidence: conf}

	case ModeEstimate:
		return Selection{
			Candidate: cands[bestIdx], Decision: model.DecisionReconstruct,
			Confidence: conf, Ambiguous: ambiguous,
		}

	default: // ModeHybrid
		if !ambiguous {
			return Selection{Candidate: cands[bestIdx], Decision: model.DecisionReconstruct, Confidence: conf}
		}
		// 模糊且无凭证：按同一对出入口的最小费额兜底（法定兜底规则）。
		min := cands[bestIdx]
		for _, c := range cands {
			if c.Quote != nil && min.Quote != nil && c.Quote.TotalFen < min.Quote.TotalFen {
				min = c
			}
		}
		return Selection{
			Candidate: min, Decision: model.DecisionMinFare,
			Confidence: conf, Ambiguous: true,
		}
	}
}

// softmaxWeights 返回与 scores 对齐的 softmax 概率（数值稳定）。
func softmaxWeights(scores []float64) []float64 {
	if len(scores) == 0 {
		return nil
	}
	best := scores[0]
	for _, s := range scores[1:] {
		if s > best {
			best = s
		}
	}
	w := make([]float64, len(scores))
	sum := 0.0
	for i, s := range scores {
		w[i] = math.Exp(s - best)
		sum += w[i]
	}
	for i := range w {
		w[i] /= sum
	}
	return w
}

// SoftmaxConfidence 返回评分最高候选的 softmax 概率。
func SoftmaxConfidence(scores []float64) float64 {
	w := softmaxWeights(scores)
	if len(w) == 0 {
		return 0
	}
	best := w[0]
	for _, x := range w[1:] {
		if x > best {
			best = x
		}
	}
	return best
}

// AllocationDivergence 衡量两份业主分账的差异，取值 [0,1]：
// Σ|a-b| / Σ(a+b)。完全一致为 0，完全不相交为 1。
func AllocationDivergence(a, b []model.Allocation) float64 {
	ma := map[string]int64{}
	mb := map[string]int64{}
	for _, x := range a {
		ma[x.OwnerID] += x.AmountFen
	}
	for _, x := range b {
		mb[x.OwnerID] += x.AmountFen
	}
	ids := map[string]bool{}
	for id := range ma {
		ids[id] = true
	}
	for id := range mb {
		ids[id] = true
	}
	var diff, sum int64
	for id := range ids {
		x, y := ma[id], mb[id]
		d := x - y
		if d < 0 {
			d = -d
		}
		diff += d
		sum += x + y
	}
	if sum == 0 {
		return 0
	}
	return float64(diff) / float64(sum)
}

// PathContainsReads 判断 reads 中的门架是否按序出现在路径节点中（子序列）。
func PathContainsReads(p model.Path, reads []model.GantryRead) bool {
	pos := 0
	for _, r := range reads {
		found := false
		for pos < len(p.Nodes) {
			if p.Nodes[pos] == r.GantryID {
				pos++
				found = true
				break
			}
			pos++
		}
		if !found {
			return false
		}
	}
	return true
}

func scorePath(g *graph.Graph, p model.Path, obsSet map[string]bool) (float64, int, int) {
	var score float64
	hits, misses := 0, 0
	for _, nid := range p.Nodes {
		n, ok := g.Node(nid)
		if !ok || n.Type != model.NodeGantry {
			continue
		}
		prob := n.ReadProb
		if prob <= 0 || prob >= 1 {
			prob = DefaultReadProb
		}
		if obsSet[nid] {
			score += math.Log(prob)
			hits++
		} else {
			score += math.Log(1 - prob)
			misses++
		}
	}
	score -= LengthPriorPerKM * float64(g.PathLengthM(p)) / 1000.0
	return score, hits, misses
}

func hasDuplicateNode(nodes []string) bool {
	seen := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if seen[n] {
			return true
		}
		seen[n] = true
	}
	return false
}
