// Package report 把 DailyReport 写出为 JSON 与 CSV（供清分中心对账/上报）。
package report

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"tollclear/model"
)

// WriteDaily 写出：
//   - clearing_<date>.json       完整报告；
//   - trip_allocations_<date>.csv 逐笔×业主分账明细（含追缴）；
//   - owner_summary_<date>.csv    业主日清算汇总。
//
// 返回写出的文件路径。
func WriteDaily(outDir, date string, rep *model.DailyReport) ([]string, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建输出目录 %s: %w", outDir, err)
	}
	var written []string

	jsonPath := filepath.Join(outDir, fmt.Sprintf("clearing_%s.json", date))
	jf, err := os.Create(jsonPath)
	if err != nil {
		return nil, err
	}
	enc := json.NewEncoder(jf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(rep); err != nil {
		jf.Close()
		return nil, err
	}
	if err := jf.Close(); err != nil {
		return nil, err
	}
	written = append(written, jsonPath)

	allocPath := filepath.Join(outDir, fmt.Sprintf("trip_allocations_%s.csv", date))
	if err := writeAllocationsCSV(allocPath, date, rep); err != nil {
		return written, err
	}
	written = append(written, allocPath)

	summaryPath := filepath.Join(outDir, fmt.Sprintf("owner_summary_%s.csv", date))
	if err := writeOwnerSummaryCSV(summaryPath, rep); err != nil {
		return written, err
	}
	written = append(written, summaryPath)

	return written, nil
}

func writeAllocationsCSV(path, date string, rep *model.DailyReport) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	// UTF-8 BOM，方便 Excel 直接打开中文。
	if _, err := f.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return err
	}
	w := csv.NewWriter(f)
	defer w.Flush()
	header := []string{"date", "record_type", "trip_id", "status", "decision", "plate", "owner_id", "owner_name", "amount_fen", "ref_id"}
	if err := w.Write(header); err != nil {
		return err
	}
	row := func(rt, tripID, status, decision, plate, oid, oname string, amount int64, ref string) error {
		return w.Write([]string{date, rt, tripID, status, decision, plate, oid, oname, strconv.FormatInt(amount, 10), ref})
	}

	for _, r := range rep.Results {
		if len(r.Allocations) == 0 {
			// 绿通免费或挂起：保留车次行，金额为 0，状态可追溯。
			name := r.Status
			switch {
			case r.Status == model.StatusSuspended:
				name = "挂起: " + r.SuspenseReason
			case hasFlag(r.Flags, model.FlagGreenExempt):
				name = "绿通免费（当期无分账）"
			}
			if err := row("toll", r.TripID, r.Status, string(r.Decision), r.Plate, "-", name, 0, ""); err != nil {
				return err
			}
			continue
		}
		for _, a := range r.Allocations {
			if err := row("toll", r.TripID, r.Status, string(r.Decision), r.Plate, a.OwnerID, a.OwnerName, a.AmountFen, ""); err != nil {
				return err
			}
		}
	}
	if rep.Audit != nil {
		for _, rcv := range rep.Audit.Recoveries {
			for _, a := range rcv.Allocations {
				if err := row("recovery", rcv.TripID, "issued", "green_audit_recovery", "", a.OwnerID, a.OwnerName, a.AmountFen, rcv.ID); err != nil {
					return err
				}
			}
		}
	}
	w.Flush()
	return w.Error()
}

func hasFlag(flags []string, want string) bool {
	for _, f := range flags {
		if f == want {
			return true
		}
	}
	return false
}

func writeOwnerSummaryCSV(path string, rep *model.DailyReport) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return err
	}
	w := csv.NewWriter(f)
	defer w.Flush()
	if err := w.Write([]string{"owner_id", "owner_name", "normal_toll_fen", "recovery_fen", "total_fen", "settled_trips"}); err != nil {
		return err
	}
	for _, o := range rep.OwnerSummary {
		if err := w.Write([]string{
			o.OwnerID, o.OwnerName,
			strconv.FormatInt(o.NormalFen, 10),
			strconv.FormatInt(o.RecoveryFen, 10),
			strconv.FormatInt(o.TotalFen, 10),
			strconv.Itoa(o.SettledTrips),
		}); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}
