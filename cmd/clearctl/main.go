// Command clearctl 是清分中心的批处理入口：加载路网与当日通行记录，
// 执行路径还原、计费、业主分账、绿通抽查追缴，并写出 JSON/CSV 报告。
//
// 用法：
//
//	clearctl run      [--data ./data] [--out ./out] [--date 2026-12-07]
//	                  [--mode hybrid|suspend|estimate]
//	                  [--audit-rate 0.2] [--audit-seed 20261207]
//	                  [--force-audit T-...-009,T-...-008]
//	clearctl validate [--data ./data]
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"tollclear/audit"
	"tollclear/clear"
	"tollclear/graph"
	"tollclear/ingest"
	"tollclear/model"
	"tollclear/reconstruct"
	"tollclear/report"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "run"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd = args[0]
		args = args[1:]
	}
	switch cmd {
	case "run":
		return runCmd(args)
	case "validate":
		return validateCmd(args)
	case "help", "-h", "--help":
		usage()
		return nil
	default:
		return fmt.Errorf("未知子命令 %q（支持 run | validate）", cmd)
	}
}

func usage() {
	fmt.Println(`clearctl — 高速公路联网清分批处理

子命令:
  run       执行日清分并输出报告
  validate  仅校验路网/记录数据

常用参数见 'clearctl run -h'。`)
}

func runCmd(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	dataDir := fs.String("data", "data", "数据目录（含 network.json 与 trips.json，或用 --network/--trips 分别指定）")
	networkPath := fs.String("network", "", "路网 JSON 路径（默认 <data>/network.json）")
	tripsPath := fs.String("trips", "", "通行记录 JSON 路径（默认 <data>/trips.json）")
	outDir := fs.String("out", "out", "报告输出目录")
	date := fs.String("date", time.Now().Format("2006-01-02"), "清算日 YYYY-MM-DD")
	mode := fs.String("mode", string(reconstruct.ModeHybrid), "拿不准路径的策略: hybrid|suspend|estimate")
	auditRate := fs.Float64("audit-rate", 0.2, "绿通抽查比例 0..1")
	auditSeed := fs.Int64("audit-seed", 1, "抽查随机种子（按日固定可复现）")
	forceAudit := fs.String("force-audit", "", "强制抽查的车次 ID，逗号分隔")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *networkPath == "" {
		*networkPath = (*dataDir) + "/network.json"
	}
	if *tripsPath == "" {
		*tripsPath = (*dataDir) + "/trips.json"
	}

	net, err := ingest.LoadNetwork(*networkPath)
	if err != nil {
		return err
	}
	if _, err := graph.Build(net); err != nil {
		return fmt.Errorf("路网拓扑校验失败: %w", err)
	}
	trips, err := ingest.LoadTrips(*tripsPath)
	if err != nil {
		return err
	}

	policy := reconstruct.Policy{
		Mode:                reconstruct.Mode(*mode),
		ConfidenceThreshold: 0.70,
		DivergenceThreshold: 0.20,
	}
	switch policy.Mode {
	case reconstruct.ModeHybrid, reconstruct.ModeSuspend, reconstruct.ModeEstimate:
	default:
		return fmt.Errorf("--mode 必须是 hybrid|suspend|estimate，得到 %q", *mode)
	}
	svc, err := clear.New(net, policy)
	if err != nil {
		return err
	}

	cfg := audit.Config{
		Rate:     *auditRate,
		Seed:     *auditSeed,
		ForceIDs: splitCSV(*forceAudit),
	}
	now := time.Now().Format(time.RFC3339)
	rep := svc.RunDaily(*date, now, trips, cfg)

	files, err := report.WriteDaily(*outDir, *date, rep)
	if err != nil {
		return fmt.Errorf("写出报告失败: %w", err)
	}
	printSummary(rep, files)
	return nil
}

func validateCmd(args []string) error {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	dataDir := fs.String("data", "data", "数据目录")
	networkPath := fs.String("network", "", "路网 JSON 路径")
	tripsPath := fs.String("trips", "", "通行记录 JSON 路径")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *networkPath == "" {
		*networkPath = *dataDir + "/network.json"
	}
	if *tripsPath == "" {
		*tripsPath = *dataDir + "/trips.json"
	}
	net, err := ingest.LoadNetwork(*networkPath)
	if err != nil {
		return err
	}
	g, err := graph.Build(net)
	if err != nil {
		return fmt.Errorf("路网拓扑校验失败: %w", err)
	}
	trips, err := ingest.LoadTrips(*tripsPath)
	if err != nil {
		return err
	}
	fmt.Printf("数据校验通过: 路网「%s」节点 %d（门架 %d / 站点 %d），区间 %d，业主 %d；通行记录 %d 笔。\n",
		net.Name, len(net.Nodes), g.GantryCount(), len(net.Nodes)-g.GantryCount(),
		len(net.Links), len(net.Owners), len(trips))
	return nil
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func fenYuan(fen int64) string {
	neg := ""
	if fen < 0 {
		neg = "-"
		fen = -fen
	}
	return fmt.Sprintf("%s%d.%02d 元", neg, fen/100, fen%100)
}

func printSummary(rep *model.DailyReport, files []string) {
	fmt.Printf("=== 清分完成 %s（策略: %s）===\n", rep.Date, rep.PolicyMode)
	fmt.Printf("路网: %s | 通行 %d 笔 | 已清分 %d | 挂起 %d\n",
		rep.NetworkName, rep.Reconciliation.TripCount,
		rep.Reconciliation.SettledTripCount, rep.Reconciliation.SuspendedCount)
	fmt.Printf("应收通行费合计: %s | 绿通减免: %s | 抽查追缴: %s | 当日清分总额: %s | 对账平衡: %v\n",
		fenYuan(rep.Reconciliation.ChargedTollFen),
		fenYuan(rep.Reconciliation.GreenWaiverFen),
		fenYuan(rep.Reconciliation.RecoveryFen),
		fenYuan(rep.Reconciliation.GrandClearingFen),
		rep.Reconciliation.Balanced)

	fmt.Println("\n-- 业主日清算 --")
	for _, o := range rep.OwnerSummary {
		fmt.Printf("  %-6s %-22s 正常 %10s 追缴 %8s 合计 %10s（%d 笔）\n",
			o.OwnerID, o.OwnerName, fenYuan(o.NormalFen), fenYuan(o.RecoveryFen),
			fenYuan(o.TotalFen), o.SettledTrips)
	}

	if len(rep.Claims) > 0 {
		fmt.Println("\n-- 凭证差异台账（待核验）--")
		for _, c := range rep.Claims {
			fmt.Printf("  %s 车次 %s 凭证 %s: 当前 %s，主张路径 %s，差额 %s（%s）\n",
				c.ID, c.TripID, c.VoucherID, fenYuan(c.CurrentFen),
				fenYuan(c.ClaimedFen), fenYuan(c.AdjustmentFen), c.Status)
		}
	}
	if rep.Audit != nil && len(rep.Audit.Findings) > 0 {
		fmt.Println("\n-- 绿通抽查 --")
		for _, f := range rep.Audit.Findings {
			extra := ""
			if f.RecoveryID != "" {
				extra = " -> 追缴单 " + f.RecoveryID
			}
			fmt.Printf("  %s: %s %s%s\n", f.TripID, f.Verdict, f.Reason, extra)
		}
	}
	susp := 0
	for _, r := range rep.Results {
		if r.Status == "suspended" {
			susp++
			fmt.Printf("\n[挂起] %s %s: %s\n", r.TripID, r.Plate, r.SuspenseReason)
		}
	}
	if susp == 0 {
		fmt.Println("\n无挂起车次。")
	}

	fmt.Println("\n-- 报告文件 --")
	for _, f := range files {
		fmt.Println("  " + f)
	}
}
