package clear_test

import (
	"testing"

	"tollclear/audit"
	"tollclear/clear"
	"tollclear/model"
	"tollclear/reconstruct"
	"tollclear/testutil"
)

func newService(t *testing.T, mode reconstruct.Mode) *clear.Service {
	t.Helper()
	policy := reconstruct.DefaultPolicy()
	if mode != "" {
		policy.Mode = mode
	}
	svc, err := clear.New(testutil.DemoNetwork(t), policy)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func resultMap(rep *model.DailyReport) map[string]model.TripResult {
	m := make(map[string]model.TripResult, len(rep.Results))
	for _, r := range rep.Results {
		m[r.TripID] = r
	}
	return m
}

func allocMap(r model.TripResult) map[string]int64 {
	m := map[string]int64{}
	for _, a := range r.Allocations {
		m[a.OwnerID] = a.AmountFen
	}
	return m
}

// TestDemoBatchEndToEnd 用 data/trips.json 的 14 笔场景验证完整清分结果。
func TestDemoBatchEndToEnd(t *testing.T) {
	trips := testutil.DemoTrips(t)
	svc := newService(t, reconstruct.ModeHybrid)
	// 强制抽查两辆有回填结论的绿通车；其余不抽样，避免随机性。
	rep := svc.RunDaily("2026-12-07", "2026-12-07T20:00:00+08:00", trips, audit.Config{
		Rate:     0,
		Seed:     20261207,
		ForceIDs: []string{"T-20261207-008", "T-20261207-009"},
	})
	by := resultMap(rep)

	if rep.TripCount != 14 || len(rep.Results) != 14 {
		t.Fatalf("报告车次 = %d，期望 14", rep.TripCount)
	}
	if rep.Reconciliation.SettledTripCount != 12 || rep.Reconciliation.SuspendedCount != 2 {
		t.Errorf("已清分/挂起 = %d/%d，期望 12/2",
			rep.Reconciliation.SettledTripCount, rep.Reconciliation.SuspendedCount)
	}
	if !rep.Reconciliation.Balanced {
		t.Error("日对账不平衡：应收 != 业主正常分账合计")
	}
	if rep.Reconciliation.ChargedTollFen != 22260 {
		t.Errorf("应收通行费 = %d 分，期望 22260（222.60 元）", rep.Reconciliation.ChargedTollFen)
	}
	if rep.Reconciliation.GreenWaiverFen != 12872 {
		t.Errorf("绿通减免 = %d 分，期望 12872", rep.Reconciliation.GreenWaiverFen)
	}
	if rep.Reconciliation.RecoveryFen != 7220 {
		t.Errorf("追缴合计 = %d 分，期望 7220", rep.Reconciliation.RecoveryFen)
	}
	if rep.Reconciliation.GrandClearingFen != 29480 {
		t.Errorf("清分总额 = %d 分，期望 29480", rep.Reconciliation.GrandClearingFen)
	}

	// T001：全程全读，唯一路径 O1=1105。
	r1 := by["T-20261207-001"]
	if r1.Status != model.StatusSettled || r1.Decision != model.DecisionReconstruct {
		t.Errorf("T001 状态/裁决异常: %s/%s", r1.Status, r1.Decision)
	}
	if r1.ChargedFen != 1105 || allocMap(r1)["O1"] != 1105 {
		t.Errorf("T001 金额/分账异常: charged=%d allocs=%+v", r1.ChargedFen, r1.Allocations)
	}

	// T002：G03 漏读被补出。
	r2 := by["T-20261207-002"]
	if r2.Decision != model.DecisionReconstruct || r2.ChargedFen != 1105 {
		t.Errorf("T002 裁决/金额异常: %s/%d", r2.Decision, r2.ChargedFen)
	}
	if len(r2.FilledGantryIDs) != 1 || r2.FilledGantryIDs[0] != "G03" {
		t.Errorf("T002 补出门架 = %v，期望 [G03]", r2.FilledGantryIDs)
	}

	// T003：三路线无记录，最小费额兜底 = 西联络 O4 624 + 南线 O2 1176 = 1800。
	r3 := by["T-20261207-003"]
	if r3.Decision != model.DecisionMinFare {
		t.Errorf("T003 裁决 = %s，期望 min_fare_fallback", r3.Decision)
	}
	if r3.ChargedFen != 1800 {
		t.Errorf("T003 兜底费 = %d，期望 1800", r3.ChargedFen)
	}
	a3 := allocMap(r3)
	if a3["O4"] != 624 || a3["O2"] != 1176 || len(a3) != 2 {
		t.Errorf("T003 分账异常: %+v", a3)
	}
	if !r3.Reconciled {
		t.Error("T003 单笔未守恒")
	}

	// T004：已核验凭证改走中央弦线（客车2类），3177 分，相对最小兜底差 466。
	r4 := by["T-20261207-004"]
	if r4.Decision != model.DecisionEvidence {
		t.Errorf("T004 裁决 = %s，期望 evidence_override", r4.Decision)
	}
	if r4.ChargedFen != 3177 {
		t.Errorf("T004 凭证路径费 = %d，期望 3177", r4.ChargedFen)
	}
	a4 := allocMap(r4)
	if a4["O1"] != 833 || a4["O4"] != 1303 || a4["O2"] != 1041 {
		t.Errorf("T004 分账异常: %+v", a4)
	}
	if r4.OverrideAdjustmentFen != 466 {
		t.Errorf("T004 相对最小兜底差额 = %d，期望 466", r4.OverrideAdjustmentFen)
	}
	if r4.SelectedPath == nil || !contains(r4.SelectedPath.Nodes, "G17") || !contains(r4.SelectedPath.Nodes, "G20") {
		t.Errorf("T004 凭证路径异常: %+v", r4.SelectedPath)
	}

	// T005：待核验凭证不覆盖清分，登记 313 分差异台账。
	r5 := by["T-20261207-005"]
	if r5.Decision != model.DecisionMinFare || r5.ChargedFen != 1800 {
		t.Errorf("T005 应先按兜底清分: %s/%d", r5.Decision, r5.ChargedFen)
	}
	if r5.Claim == nil || r5.Claim.Status != "pending_verification" || r5.Claim.AdjustmentFen != 313 {
		t.Errorf("T005 差异台账异常: %+v", r5.Claim)
	}
	if len(rep.Claims) != 1 || rep.Claims[0].TripID != "T-20261207-005" {
		t.Errorf("日报台账条数异常: %+v", rep.Claims)
	}

	// T006：3 轴 27t 无附加，O5 1810。
	r6 := by["T-20261207-006"]
	if r6.ChargedFen != 1810 || allocMap(r6)["O5"] != 1810 {
		t.Errorf("T006 金额/分账异常: %d %+v", r6.ChargedFen, r6.Allocations)
	}

	// T007：6 轴 55t 轴重联合计费 7573（O4 4735 + O1 2838），补出 G28。
	r7 := by["T-20261207-007"]
	if r7.ChargedFen != 7573 {
		t.Errorf("T007 车费 = %d，期望 7573", r7.ChargedFen)
	}
	a7 := allocMap(r7)
	if a7["O4"] != 4735 || a7["O1"] != 2838 {
		t.Errorf("T007 分账异常: %+v", a7)
	}
	if len(r7.FilledGantryIDs) != 1 || r7.FilledGantryIDs[0] != "G28" {
		t.Errorf("T007 补出门架 = %v，期望 [G28]", r7.FilledGantryIDs)
	}

	// T008：合格绿通免费 4698，无分账。
	r8 := by["T-20261207-008"]
	if r8.ChargedFen != 0 || r8.GreenWaiverFen != 4698 || len(r8.Allocations) != 0 {
		t.Errorf("T008 绿通免费异常: charged=%d waiver=%d allocs=%d",
			r8.ChargedFen, r8.GreenWaiverFen, len(r8.Allocations))
	}

	// T009：伪报绿通当期免费 7220，抽查失败生成追缴单并按三业主分账。
	r9 := by["T-20261207-009"]
	if r9.ChargedFen != 0 || r9.GreenWaiverFen != 7220 {
		t.Errorf("T009 当期绿免异常: charged=%d waiver=%d", r9.ChargedFen, r9.GreenWaiverFen)
	}
	if r9.Recovery == nil || r9.Recovery.AmountFen != 7220 {
		t.Fatalf("T009 追缴单异常: %+v", r9.Recovery)
	}
	ra := allocMap(model.TripResult{Allocations: r9.Recovery.Allocations})
	if ra["O1"] != 1843 || ra["O4"] != 3096 || ra["O2"] != 2281 {
		t.Errorf("T009 追缴分账异常: %+v", ra)
	}
	if rep.Audit == nil || len(rep.Audit.Recoveries) != 1 || rep.Audit.TotalRecoveryFen != 7220 {
		t.Errorf("审计报告追缴异常: %+v", rep.Audit)
	}
	var failFinding bool
	for _, f := range rep.Audit.Findings {
		if f.TripID == "T-20261207-009" && f.Verdict == "fail" && f.RecoveryID == r9.Recovery.ID {
			failFinding = true
		}
	}
	if !failFinding {
		t.Error("审计报告缺少 T009 fail 结论与追缴单关联")
	}

	// T010：未知门架 -> 挂起。
	r10 := by["T-20261207-010"]
	if r10.Status != model.StatusSuspended || !containsStr(r10.SuspenseReason, "G99") {
		t.Errorf("T010 应因未知门架挂起: status=%s reason=%s", r10.Status, r10.SuspenseReason)
	}

	// T011：货车轴重缺失 -> 挂起。
	r11 := by["T-20261207-011"]
	if r11.Status != model.StatusSuspended || !containsStr(r11.SuspenseReason, "轴数") {
		t.Errorf("T011 应因计费要素缺失挂起: status=%s reason=%s", r11.Status, r11.SuspenseReason)
	}

	// T012：G15 消歧 -> 高置信还原（不是兜底标签），海东联络 O3 985 + 南线 O2 1176。
	r12 := by["T-20261207-012"]
	if r12.Decision != model.DecisionReconstruct {
		t.Errorf("T012 裁决 = %s，期望 reconstructed（G15 已消歧）", r12.Decision)
	}
	if r12.Confidence < 0.95 {
		t.Errorf("T012 置信度 = %.3f，期望 >0.95", r12.Confidence)
	}
	if r12.ChargedFen != 2161 {
		t.Errorf("T012 车费 = %d，期望 2161", r12.ChargedFen)
	}
	a12 := allocMap(r12)
	if a12["O3"] != 985 || a12["O2"] != 1176 {
		t.Errorf("T012 分账异常: %+v", a12)
	}

	// T013：反向无记录，评分首选即最小费额路线（O4 624 + O1 1105 = 1729）。
	r13 := by["T-20261207-013"]
	if r13.ChargedFen != 1729 {
		t.Errorf("T013 车费 = %d，期望 1729", r13.ChargedFen)
	}
	a13 := allocMap(r13)
	if a13["O4"] != 624 || a13["O1"] != 1105 {
		t.Errorf("T013 分账异常: %+v", a13)
	}

	// T014：绿通免费 954（未抽样时无审计结论）。
	r14 := by["T-20261207-014"]
	if r14.ChargedFen != 0 || r14.GreenWaiverFen != 954 {
		t.Errorf("T014 绿免异常: %+v", r14)
	}

	// 业主汇总与对账。
	summary := map[string]model.OwnerSettlement{}
	for _, o := range rep.OwnerSummary {
		summary[o.OwnerID] = o
	}
	wantSummary := map[string][3]int64{ // normal, recovery, total
		"O1": {6986, 1843, 8829},
		"O2": {4569, 2281, 6850},
		"O3": {985, 0, 985},
		"O4": {7910, 3096, 11006},
		"O5": {1810, 0, 1810},
	}
	if len(summary) != 5 {
		t.Fatalf("业主汇总数 = %d，期望 5", len(summary))
	}
	for id, w := range wantSummary {
		o := summary[id]
		if o.NormalFen != w[0] || o.RecoveryFen != w[1] || o.TotalFen != w[2] {
			t.Errorf("业主 %s 汇总 = normal %d recovery %d total %d，期望 %d/%d/%d",
				id, o.NormalFen, o.RecoveryFen, o.TotalFen, w[0], w[1], w[2])
		}
	}
}

// TestSuspendMode 验证 suspend 策略把 T003 这类模糊车次挂起，而确定车次照常清分。
func TestSuspendMode(t *testing.T) {
	trips := testutil.DemoTrips(t)
	svc := newService(t, reconstruct.ModeSuspend)

	r3 := svc.ClearTrip(testutil.TripByID(t, trips, "T-20261207-003"))
	if r3.Status != model.StatusSuspended {
		t.Errorf("suspend 模式下 T003 应挂起，实际 %s（%s）", r3.Status, r3.SuspenseReason)
	}
	r1 := svc.ClearTrip(testutil.TripByID(t, trips, "T-20261207-001"))
	if r1.Status != model.StatusSettled {
		t.Errorf("suspend 模式下 T001 应正常清分: %s", r1.SuspenseReason)
	}
}

// TestEstimateMode 验证 estimate 策略不挂起，T003 按评分首选先分并打低置信标。
func TestEstimateMode(t *testing.T) {
	trips := testutil.DemoTrips(t)
	svc := newService(t, reconstruct.ModeEstimate)

	r3 := svc.ClearTrip(testutil.TripByID(t, trips, "T-20261207-003"))
	if r3.Status != model.StatusSettled || r3.Decision != model.DecisionReconstruct {
		t.Fatalf("estimate 模式 T003 应按估计清分: status=%s decision=%s", r3.Status, r3.Decision)
	}
	if !contains(r3.Flags, model.FlagLowConfidence) {
		t.Errorf("estimate 模式模糊车次应打 low_confidence 标: %v", r3.Flags)
	}
}

func contains(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func containsStr(s, sub string) bool {
	return len(s) >= len(sub) && indexOf(s, sub) >= 0
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
