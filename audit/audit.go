// Package audit 处理鲜活农产品（绿通）免费车的事后抽查与追缴。
//
// 流程：对当日绿通申报车次按固定种子抽样（可强制指定车次）；
// 抽查结论来自路检/稽核系统回填的 Trip.Green.SpotCheck：
//   - pass：合格，不处理；
//   - fail：按普通货车对还原路径重新计费，生成追缴单并按业主分账；
//   - 已抽中但尚无结论：记 pending，等待回填。
//
// 抽样使用独立 rand 源且只按绿通车次顺序消费，相同配置结果可复现。
package audit

import (
	"fmt"
	"math/rand"
	"strings"

	"tollclear/graph"
	"tollclear/model"
	"tollclear/toll"
)

// Config 抽查配置。
type Config struct {
	// Rate 抽样比例 [0,1]。
	Rate float64
	// Seed 随机种子（按清算日固定，保证可复现/可审计）。
	Seed int64
	// ForceIDs 强制纳入抽查的车次 ID（专项检查/线索举报）。
	ForceIDs []string
}

// Run 执行抽查并产出报告（含追缴单）。
func Run(date, now string, trips []model.Trip, results []model.TripResult, g *graph.Graph, cfg Config) *model.AuditReport {
	rep := &model.AuditReport{
		Date:         date,
		SampleRate:   cfg.Rate,
		Seed:         cfg.Seed,
		ForceTripIDs: append([]string(nil), cfg.ForceIDs...),
		Findings:     []model.AuditFinding{},
		Recoveries:   []model.RecoveryOrder{},
	}
	force := make(map[string]bool, len(cfg.ForceIDs))
	for _, id := range cfg.ForceIDs {
		force[id] = true
	}
	rng := rand.New(rand.NewSource(cfg.Seed))

	resByID := make(map[string]model.TripResult, len(results))
	for _, r := range results {
		resByID[r.TripID] = r
	}

	seq := 0
	for _, t := range trips {
		if t.Green == nil || !t.Green.Declared {
			continue
		}
		rep.GreenTripCount++

		selected := force[t.ID]
		if !selected {
			selected = rng.Float64() < cfg.Rate
		}
		if !selected {
			continue
		}
		rep.SampledCount++

		finding := model.AuditFinding{
			TripID:      t.ID,
			GreenCertID: t.Green.CertID,
			Sampled:     true,
		}

		if sc := t.Green.SpotCheck; sc != nil {
			finding.Verdict = string(sc.Result)
			finding.Reason = sc.Reason
			finding.Inspector = sc.Inspector
		} else {
			finding.Verdict = "pending"
			finding.Reason = "已抽中绿通抽查，路检结论尚未回填"
			rep.Findings = append(rep.Findings, finding)
			continue
		}

		if finding.Verdict == string(model.SpotFail) {
			rec, err := buildRecovery(date, now, seq+1, t, resByID[t.ID], g, finding)
			if err != nil {
				// 无法生成追缴单（如路径缺失/费率缺失）：如实记录，不静默丢弃。
				finding.Reason = strings.TrimSpace(finding.Reason + "；追缴单生成失败: " + err.Error())
			} else {
				seq++
				rep.Recoveries = append(rep.Recoveries, rec)
				rep.TotalRecoveryFen += rec.AmountFen
				finding.RecoveryID = rec.ID
			}
		}
		rep.Findings = append(rep.Findings, finding)
	}
	return rep
}

func buildRecovery(date, now string, seq int, t model.Trip, res model.TripResult, g *graph.Graph, f model.AuditFinding) (model.RecoveryOrder, error) {
	if res.SelectedPath == nil {
		return model.RecoveryOrder{}, fmt.Errorf("该车次没有已还原路径（状态=%s, 原因=%s）", res.Status, res.SuspenseReason)
	}
	q, err := toll.Quote(g, t.Vehicle, *res.SelectedPath)
	if err != nil {
		return model.RecoveryOrder{}, err
	}
	reason := f.Reason
	if reason == "" {
		reason = "绿通抽查不合格，按普通货车重新计费并追缴"
	}
	return model.RecoveryOrder{
		ID:          fmt.Sprintf("RCV-%s-%03d", strings.ReplaceAll(date, "-", ""), seq),
		TripID:      t.ID,
		Kind:        "green_channel_audit",
		Reason:      reason,
		AmountFen:   q.TotalFen,
		Allocations: q.Allocations,
		Status:      "issued",
		Inspector:   f.Inspector,
		CreatedAt:   now,
	}, nil
}
