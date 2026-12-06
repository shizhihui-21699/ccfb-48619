package reconstruct_test

import (
	"testing"

	"tollclear/graph"
	"tollclear/model"
	"tollclear/reconstruct"
	"tollclear/testutil"
	"tollclear/toll"
)

func demoGraph(t *testing.T) *graph.Graph {
	t.Helper()
	g, err := graph.Build(testutil.DemoNetwork(t))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func priceAll(t *testing.T, g *graph.Graph, v model.Vehicle, cands []*reconstruct.Candidate) {
	t.Helper()
	for _, c := range cands {
		q, err := toll.Quote(g, v, c.Path)
		if err != nil {
			t.Fatalf("候选报价失败: %v", err)
		}
		c.Quote = q
	}
}

// 漏读 G03 时，最佳候选必须补出 G03 且为唯一高置信路径。
func TestGenerateFillsMissedGantry(t *testing.T) {
	g := demoGraph(t)
	trips := testutil.DemoTrips(t)
	tr := testutil.TripByID(t, trips, "T-20261207-002")

	cands, err := reconstruct.Generate(g, tr.EntryStation, tr.ExitStation, tr.Reads)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 {
		t.Fatalf("T002 候选数 = %d，期望 1（链状拓扑）", len(cands))
	}
	want := []string{"S01", "G01", "G02", "G03", "G04", "G05", "S02"}
	got := cands[0].Path.Nodes
	if len(got) != len(want) {
		t.Fatalf("路径节点 = %v，期望 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("路径节点 = %v，期望 %v", got, want)
		}
	}
	if cands[0].ReadMisses != 1 {
		t.Errorf("漏读门架数 = %d，期望 1（G03）", cands[0].ReadMisses)
	}
}

// 未知门架记录必须返回 AnchorError，而不是产出瞎猜路径。
func TestGenerateUnknownGantry(t *testing.T) {
	g := demoGraph(t)
	_, err := reconstruct.Generate(g, "S01", "S02",
		[]model.GantryRead{{GantryID: "G99"}, {GantryID: "G04"}})
	if err == nil {
		t.Fatal("未知门架应返回错误")
	}
	if ae, ok := err.(*reconstruct.AnchorError); !ok || ae.ID != "G99" {
		t.Fatalf("期望 AnchorError(G99)，得到 %T: %v", err, err)
	}
}

// S01->S04 无记录：至少枚举三条路线；hybrid 策略在模糊时选最小费额候选。
func TestSelectMinFareOnAmbiguous(t *testing.T) {
	g := demoGraph(t)
	cands, err := reconstruct.Generate(g, "S01", "S04", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) < 3 {
		t.Fatalf("S01->S04 候选数 = %d，期望至少 3 条路线", len(cands))
	}
	priceAll(t, g, model.Vehicle{Kind: model.KindPassenger, CarClass: 1}, cands)

	sel := reconstruct.Select(reconstruct.DefaultPolicy(), cands)
	if sel.SuspendReason != "" {
		t.Fatalf("hybrid 不应挂起: %s", sel.SuspendReason)
	}
	if sel.Decision != model.DecisionMinFare {
		t.Errorf("模糊多路径应裁决 min_fare_fallback，得到 %s", sel.Decision)
	}
	minFee := cands[0].Quote.TotalFen
	for _, c := range cands {
		if c.Quote.TotalFen < minFee {
			minFee = c.Quote.TotalFen
		}
	}
	if sel.Candidate.Quote.TotalFen != minFee {
		t.Errorf("选中费额 %d 不是最小费额 %d", sel.Candidate.Quote.TotalFen, minFee)
	}
	if sel.Candidate.Quote.TotalFen != 1800 {
		t.Errorf("最小费额 = %d，期望 1800（西联络+南线）", sel.Candidate.Quote.TotalFen)
	}
}

// G15 唯一观测点指向海东联络+南线，置信度应接近 1，按还原采用而非兜底。
func TestSelectObservedGantryDisambiguates(t *testing.T) {
	g := demoGraph(t)
	cands, err := reconstruct.Generate(g, "S02", "S03", []model.GantryRead{{GantryID: "G15"}})
	if err != nil {
		t.Fatal(err)
	}
	priceAll(t, g, model.Vehicle{Kind: model.KindPassenger, CarClass: 1}, cands)
	sel := reconstruct.Select(reconstruct.DefaultPolicy(), cands)
	if sel.Decision != model.DecisionReconstruct {
		t.Errorf("G15 消歧后应 reconstructed，得到 %s（conf=%.3f ambiguous=%v）",
			sel.Decision, sel.Confidence, sel.Ambiguous)
	}
	if sel.Confidence < 0.95 {
		t.Errorf("G15 消歧置信度 = %.3f，期望 >0.95", sel.Confidence)
	}
	path := sel.Candidate.Path.Nodes
	wantSub := []string{"S02", "G14", "G15", "G16", "S04", "G11"}
	if !containsSubsequence(path, wantSub) {
		t.Errorf("还原路径 %v 不含期望子序列 %v", path, wantSub)
	}
}

// suspend 模式下模糊候选应挂起；estimate 模式应直接采用评分首选。
func TestPolicyModes(t *testing.T) {
	g := demoGraph(t)
	cands, err := reconstruct.Generate(g, "S01", "S04", nil)
	if err != nil {
		t.Fatal(err)
	}
	priceAll(t, g, model.Vehicle{Kind: model.KindPassenger, CarClass: 1}, cands)

	susp := reconstruct.Select(reconstruct.Policy{
		Mode: reconstruct.ModeSuspend, ConfidenceThreshold: 0.70, DivergenceThreshold: 0.20,
	}, cands)
	if susp.SuspendReason == "" {
		t.Error("suspend 模式对模糊候选应给出挂起原因")
	}

	est := reconstruct.Select(reconstruct.Policy{
		Mode: reconstruct.ModeEstimate, ConfidenceThreshold: 0.70, DivergenceThreshold: 0.20,
	}, cands)
	if est.Decision != model.DecisionReconstruct || !est.Ambiguous {
		t.Errorf("estimate 模式应采用首选并标记 ambiguous，得到 decision=%s ambiguous=%v",
			est.Decision, est.Ambiguous)
	}
}

func TestAllocationDivergence(t *testing.T) {
	a := []model.Allocation{{OwnerID: "O1", AmountFen: 100}, {OwnerID: "O2", AmountFen: 200}}
	b := []model.Allocation{{OwnerID: "O1", AmountFen: 100}, {OwnerID: "O2", AmountFen: 200}}
	if d := reconstruct.AllocationDivergence(a, b); d != 0 {
		t.Errorf("完全一致差异 = %v，期望 0", d)
	}
	c := []model.Allocation{{OwnerID: "O3", AmountFen: 300}}
	if d := reconstruct.AllocationDivergence(a, c); d != 1 {
		t.Errorf("完全不相交差异 = %v，期望 1", d)
	}
}

func containsSubsequence(haystack, needle []string) bool {
	pos := 0
	for _, x := range haystack {
		if pos < len(needle) && x == needle[pos] {
			pos++
		}
	}
	return pos == len(needle)
}
