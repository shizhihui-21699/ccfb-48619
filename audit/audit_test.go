package audit_test

import (
	"testing"

	"tollclear/audit"
	"tollclear/clear"
	"tollclear/model"
	"tollclear/reconstruct"
	"tollclear/testutil"
)

// 固定种子下抽样结果可复现；强制抽查的不合格绿通车生成正确追缴单。
func TestAuditSamplingAndRecovery(t *testing.T) {
	trips := testutil.DemoTrips(t)
	svc, err := clear.New(testutil.DemoNetwork(t), reconstruct.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	results := make([]model.TripResult, 0, len(trips))
	for _, tr := range trips {
		results = append(results, svc.ClearTrip(tr))
	}
	g := svc.Graph()

	// 1) 相同配置两次运行，抽样集合必须一致（可审计/可复现）。
	cfg := audit.Config{Rate: 0.5, Seed: 20261207}
	rep1 := audit.Run("2026-12-07", "2026-12-07T20:00:00+08:00", trips, results, g, cfg)
	rep2 := audit.Run("2026-12-07", "2026-12-07T20:00:00+08:00", trips, results, g, cfg)
	if len(rep1.Findings) != len(rep2.Findings) {
		t.Fatalf("抽样结果不可复现: %d vs %d", len(rep1.Findings), len(rep2.Findings))
	}
	for i := range rep1.Findings {
		if rep1.Findings[i].TripID != rep2.Findings[i].TripID || rep1.Findings[i].Verdict != rep2.Findings[i].Verdict {
			t.Fatalf("第 %d 条抽查结论不一致: %+v vs %+v", i, rep1.Findings[i], rep2.Findings[i])
		}
	}
	if rep1.GreenTripCount != 3 {
		t.Errorf("绿通车数量 = %d，期望 3（008/009/014）", rep1.GreenTripCount)
	}

	// 2) 强制 T009 抽查且其回填结论为 fail：追缴 7220 并按三业主分账。
	force := audit.Config{Rate: 0, Seed: 1, ForceIDs: []string{"T-20261207-009"}}
	rep := audit.Run("2026-12-07", "2026-12-07T20:00:00+08:00", trips, results, g, force)
	if len(rep.Recoveries) != 1 {
		t.Fatalf("追缴单数 = %d，期望 1", len(rep.Recoveries))
	}
	rcv := rep.Recoveries[0]
	if rcv.TripID != "T-20261207-009" || rcv.AmountFen != 7220 || rcv.Status != "issued" {
		t.Errorf("追缴单异常: %+v", rcv)
	}
	sum := int64(0)
	for _, a := range rcv.Allocations {
		sum += a.AmountFen
	}
	if sum != rcv.AmountFen {
		t.Errorf("追缴分账合计 %d != 追缴金额 %d", sum, rcv.AmountFen)
	}
	if rcv.ID != "RCV-20261207-001" {
		t.Errorf("追缴单编号 = %s，期望 RCV-20261207-001", rcv.ID)
	}

	// 3) 抽中但无结论的绿通车记 pending，不生成追缴单。
	pendingCfg := audit.Config{Rate: 1, Seed: 1}
	repAll := audit.Run("2026-12-07", "now", trips, results, g, pendingCfg)
	var sawPending bool
	for _, f := range repAll.Findings {
		if f.TripID == "T-20261207-014" && f.Verdict == "pending" {
			sawPending = true
		}
	}
	if !sawPending {
		t.Error("rate=1 时 T014 无抽查结论应产生 pending 发现")
	}
}
