package toll_test

import (
	"testing"

	"tollclear/graph"
	"tollclear/model"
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

// 手工核算的精确金额（单位：分），覆盖轴型费率、计重附加与区间四舍五入。
func TestQuoteHandCalculated(t *testing.T) {
	g := demoGraph(t)

	// T-006：S07->S03 西山支线，3 轴 27t（=参考重量，无附加），
	// 长度 3.6+4.2+4.8+5.5=18.1km，O5 三轴 100 分/km -> 1810 分。
	p6, err := g.PathFromNodes([]string{"S07", "G26", "G25", "G24", "S03"})
	if err != nil {
		t.Fatal(err)
	}
	q6, err := toll.Quote(g, model.Vehicle{Kind: model.KindTruck, Axles: 3, TotalWeightT: 27}, p6)
	if err != nil {
		t.Fatal(err)
	}
	if q6.TotalFen != 1810 {
		t.Errorf("T006 车费 = %d 分，期望 1810", q6.TotalFen)
	}
	if len(q6.Allocations) != 1 || q6.Allocations[0].OwnerID != "O5" || q6.Allocations[0].AmountFen != 1810 {
		t.Errorf("T006 分账异常: %+v", q6.Allocations)
	}

	// T-007：S08->S02，6 轴 55t（超参考 49t 共 6t）。
	// O4 段 18.0km：轴费 4411 + 计重附加 324 = 4735；
	// O1 段 11.0km：轴费 2640 + 计重附加 198 = 2838；合计 7573。
	p7, err := g.PathFromNodes([]string{"S08", "G28", "G27", "S05", "G18", "G17", "G03", "G04", "G05", "S02"})
	if err != nil {
		t.Fatal(err)
	}
	q7, err := toll.Quote(g, model.Vehicle{Kind: model.KindTruck, Axles: 6, TotalWeightT: 55}, p7)
	if err != nil {
		t.Fatal(err)
	}
	if q7.TotalFen != 7573 {
		t.Errorf("T007 车费 = %d 分，期望 7573", q7.TotalFen)
	}
	wantAlloc := map[string]int64{"O4": 4735, "O1": 2838}
	if len(q7.Allocations) != 2 {
		t.Fatalf("T007 分账条数 = %d，期望 2: %+v", len(q7.Allocations), q7.Allocations)
	}
	for _, a := range q7.Allocations {
		if a.AmountFen != wantAlloc[a.OwnerID] {
			t.Errorf("T007 业主 %s 分账 = %d，期望 %d", a.OwnerID, a.AmountFen, wantAlloc[a.OwnerID])
		}
	}

	// T-009 追缴路径（中央弦线）：4 轴 38t（超 36t 共 2t）= 7220 分。
	p9, err := g.PathFromNodes([]string{
		"S01", "G01", "G02", "G03", "G17", "G18", "S05", "G19", "G20",
		"G08", "G09", "G10", "G11", "S04",
	})
	if err != nil {
		t.Fatal(err)
	}
	q9, err := toll.Quote(g, model.Vehicle{Kind: model.KindTruck, Axles: 4, TotalWeightT: 38}, p9)
	if err != nil {
		t.Fatal(err)
	}
	if q9.TotalFen != 7220 {
		t.Errorf("T009 追缴车费 = %d 分，期望 7220", q9.TotalFen)
	}
	want9 := map[string]int64{"O1": 1843, "O4": 3096, "O2": 2281}
	for _, a := range q9.Allocations {
		if a.AmountFen != want9[a.OwnerID] {
			t.Errorf("T009 业主 %s 分账 = %d，期望 %d", a.OwnerID, a.AmountFen, want9[a.OwnerID])
		}
	}
}

func TestPassengerPerEdgeRounding(t *testing.T) {
	g := demoGraph(t)
	// L07 = S03-G06，3500m，O2 客车1类 45 分/km：45*3.5=157.5 -> 四舍五入 158 分。
	p, err := g.PathFromNodes([]string{"S03", "G06"})
	if err != nil {
		t.Fatal(err)
	}
	q, err := toll.Quote(g, model.Vehicle{Kind: model.KindPassenger, CarClass: 1}, p)
	if err != nil {
		t.Fatal(err)
	}
	if q.TotalFen != 158 {
		t.Errorf("L07 客车费 = %d，期望 158（157.5  half-up）", q.TotalFen)
	}
}

func TestAxleKey(t *testing.T) {
	cases := map[int]int{1: 2, 2: 2, 3: 3, 4: 4, 5: 5, 6: 6, 7: 6, 10: 6}
	for in, want := range cases {
		if got := toll.AxleKey(in); got != want {
			t.Errorf("AxleKey(%d) = %d，期望 %d", in, got, want)
		}
	}
}

func TestMissingRateCardReturnsError(t *testing.T) {
	g := demoGraph(t)
	p, _ := g.PathFromNodes([]string{"S03", "G06"})
	// 客车 9 类不存在于费率卡。
	if _, err := toll.Quote(g, model.Vehicle{Kind: model.KindPassenger, CarClass: 9}, p); err == nil {
		t.Fatal("缺少费率卡时应返回错误")
	}
}
