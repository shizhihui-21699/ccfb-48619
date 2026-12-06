// Package clear 是清分核心服务：把一笔通行记录变成「路径裁决 + 计费 + 业主分账」，
// 并把全天结果汇总为 DailyReport（业主清算、差异台账、抽查追缴、对账守恒）。
package clear

import (
	"fmt"

	"tollclear/audit"
	"tollclear/graph"
	"tollclear/model"
	"tollclear/reconstruct"
	"tollclear/toll"
)

// Service 清分服务（无状态部分 + 不可变路网，可并发使用；日报告由调用方持有）。
type Service struct {
	g      *graph.Graph
	net    *model.Network
	policy reconstruct.Policy
}

// New 构建清分服务并校验路网。
func New(net *model.Network, policy reconstruct.Policy) (*Service, error) {
	g, err := graph.Build(net)
	if err != nil {
		return nil, err
	}
	if policy.Mode == "" {
		policy = reconstruct.DefaultPolicy()
	}
	if policy.ConfidenceThreshold == 0 {
		policy.ConfidenceThreshold = reconstruct.DefaultPolicy().ConfidenceThreshold
	}
	if policy.DivergenceThreshold == 0 {
		policy.DivergenceThreshold = reconstruct.DefaultPolicy().DivergenceThreshold
	}
	return &Service{g: g, net: net, policy: policy}, nil
}

// Graph 暴露底层图（测试/审计复用）。
func (s *Service) Graph() *graph.Graph { return s.g }

// Policy 返回当前裁决策略。
func (s *Service) Policy() reconstruct.Policy { return s.policy }

// ClearTrip 处理单笔通行，永远返回结果（硬异常表现为 Status=suspended，不 panic）。
func (s *Service) ClearTrip(t model.Trip) model.TripResult {
	res := model.TripResult{
		TripID: t.ID,
		Date:   t.Date,
		Plate:  t.Vehicle.Plate,
		Flags:  []string{},
	}

	v := normalizeVehicle(t.Vehicle)
	if err := validateBilling(v); err != nil {
		res.Status = model.StatusSuspended
		res.SuspenseReason = err.Error()
		return res
	}

	cands, err := reconstruct.Generate(s.g, t.EntryStation, t.ExitStation, t.Reads)
	if err != nil {
		res.Status = model.StatusSuspended
		res.SuspenseReason = "路径还原失败: " + err.Error()
		return res
	}
	for _, c := range cands {
		q, qerr := toll.Quote(s.g, v, c.Path)
		if qerr != nil {
			res.Status = model.StatusSuspended
			res.SuspenseReason = "计费失败: " + qerr.Error()
			res.Candidates = candidateViews(cands)
			return res
		}
		c.Quote = q
	}
	res.CandidateCount = len(cands)

	// 优先级 1：已核验凭证指定的路径。
	if t.Voucher != nil && t.Voucher.Status == model.VoucherVerified && len(t.Voucher.ClaimedPath) > 0 {
		p, perr := s.g.PathFromNodes(t.Voucher.ClaimedPath)
		if perr != nil || !reconstruct.PathContainsReads(p, t.Reads) {
			res.Status = model.StatusSuspended
			res.SuspenseReason = "凭证主张路径在路网中不成立，或与门架记录顺序矛盾，需人工核验凭证"
			res.Candidates = candidateViews(cands)
			return res
		}
		q, qerr := toll.Quote(s.g, v, p)
		if qerr != nil {
			res.Status = model.StatusSuspended
			res.SuspenseReason = "凭证路径计费失败: " + qerr.Error()
			return res
		}
		// 凭证改道的差异基准是「同一出入口对、同车型」的法定最小费额
		// （不带本车门架约束），而不是被观测锚点收窄后的候选集。
		pairMin := s.pairMinFee(v, t.EntryStation, t.ExitStation)
		s.finishSettled(&res, t, v, &reconstruct.Candidate{Path: p, Quote: q},
			model.DecisionEvidence, cands, 1.0)
		res.Flags = append(res.Flags, model.FlagEvidenceOverride)
		if pairMin > 0 {
			res.OverrideAdjustmentFen = q.TotalFen - pairMin
		}
		return res
	}

	// 优先级 2/3：还原置信裁决（hybrid 下模糊转最小费额兜底）。
	sel := reconstruct.Select(s.policy, cands)
	if sel.SuspendReason != "" {
		res.Status = model.StatusSuspended
		res.SuspenseReason = sel.SuspendReason
		res.Confidence = sel.Confidence
		res.Ambiguous = sel.Ambiguous
		res.Candidates = candidateViews(cands)
		return res
	}

	res.Confidence = sel.Confidence
	res.Ambiguous = sel.Ambiguous
	if sel.Decision == model.DecisionMinFare {
		res.Flags = append(res.Flags, model.FlagMinFareFallback)
	}
	if sel.Ambiguous && s.policy.Mode == reconstruct.ModeEstimate {
		res.Flags = append(res.Flags, model.FlagLowConfidence)
	}
	s.finishSettled(&res, t, v, sel.Candidate, sel.Decision, cands, sel.Confidence)

	// 待核验凭证：不覆盖清分，登记差异调整台账。
	if t.Voucher != nil && t.Voucher.Status == model.VoucherPending {
		res.Claim = s.buildClaim(t, v, &res)
	}
	return res
}

// RunDaily 执行全天清分 + 绿通抽查，并汇总业主清算与对账。
func (s *Service) RunDaily(date, now string, trips []model.Trip, acfg audit.Config) *model.DailyReport {
	rep := &model.DailyReport{
		Date:         date,
		GeneratedAt:  now,
		NetworkName:  s.net.Name,
		PolicyMode:   string(s.policy.Mode),
		TripCount:    len(trips),
		Results:      []model.TripResult{},
		OwnerSummary: []model.OwnerSettlement{},
		Claims:       []model.Claim{},
	}
	rep.Reconciliation.TripCount = len(trips)

	results := make([]model.TripResult, 0, len(trips))
	for _, t := range trips {
		results = append(results, s.ClearTrip(t))
	}

	arep := audit.Run(date, now, trips, results, s.g, acfg)
	rep.Audit = arep
	recByTrip := make(map[string]model.RecoveryOrder, len(arep.Recoveries))
	for _, rcv := range arep.Recoveries {
		recByTrip[rcv.TripID] = rcv
	}

	owners := map[string]*model.OwnerSettlement{}
	order := []string{}
	getOwner := func(id string) *model.OwnerSettlement {
		if o, ok := owners[id]; ok {
			return o
		}
		o, _ := s.g.Owner(id)
		os := &model.OwnerSettlement{OwnerID: id, OwnerName: o.Name}
		owners[id] = os
		order = append(order, id)
		return os
	}

	for i := range results {
		r := &results[i]
		if r.Status != model.StatusSettled {
			rep.Reconciliation.SuspendedCount++
			continue
		}
		rep.Reconciliation.SettledTripCount++
		rep.Reconciliation.ChargedTollFen += r.ChargedFen
		rep.Reconciliation.GreenWaiverFen += r.GreenWaiverFen

		counted := map[string]bool{}
		for _, a := range r.Allocations {
			os := getOwner(a.OwnerID)
			os.NormalFen += a.AmountFen
			os.TotalFen += a.AmountFen
			if a.AmountFen > 0 && !counted[a.OwnerID] {
				counted[a.OwnerID] = true
				os.SettledTrips++
			}
		}
		if r.Claim != nil {
			rep.Claims = append(rep.Claims, *r.Claim)
		}
		if rcv, ok := recByTrip[r.TripID]; ok {
			rc := rcv
			r.Recovery = &rc
		}
	}

	for _, rcv := range arep.Recoveries {
		rep.Reconciliation.RecoveryFen += rcv.AmountFen
		for _, a := range rcv.Allocations {
			os := getOwner(a.OwnerID)
			os.RecoveryFen += a.AmountFen
			os.TotalFen += a.AmountFen
		}
	}

	for _, id := range order {
		rep.OwnerSummary = append(rep.OwnerSummary, *owners[id])
	}
	rep.Results = results

	rep.Reconciliation.AllocatedTollFen = 0
	for _, o := range rep.OwnerSummary {
		// 正常分账口径只含普通清分（recovery 单列），用于与 ChargedTollFen 守恒核对。
		rep.Reconciliation.AllocatedTollFen += o.NormalFen
	}
	rep.Reconciliation.GrandClearingFen = rep.Reconciliation.ChargedTollFen + rep.Reconciliation.RecoveryFen
	rep.Reconciliation.Balanced =
		rep.Reconciliation.ChargedTollFen == rep.Reconciliation.AllocatedTollFen
	return rep
}

// finishSettled 填充清分结果的路径/报价/分账/绿免/漏读补全等公共字段。
func (s *Service) finishSettled(
	res *model.TripResult,
	t model.Trip,
	v model.Vehicle,
	c *reconstruct.Candidate,
	decision model.Decision,
	all []*reconstruct.Candidate,
	confidence float64,
) {
	q := c.Quote
	res.Status = model.StatusSettled
	res.Decision = decision
	res.SelectedPath = &c.Path
	res.Quote = q
	res.CandidateCount = len(all)
	res.Confidence = confidence
	res.Candidates = candidateViews(all)

	obs := make(map[string]bool, len(t.Reads))
	for _, r := range t.Reads {
		obs[r.GantryID] = true
	}
	for _, nid := range c.Path.Nodes {
		if n, ok := s.g.Node(nid); ok && n.Type == model.NodeGantry && !obs[nid] {
			res.FilledGantryIDs = append(res.FilledGantryIDs, nid)
		}
	}
	if len(res.FilledGantryIDs) > 0 {
		res.Flags = append(res.Flags, model.FlagMissedReads)
	}

	charged := q.TotalFen
	alloc := q.Allocations
	if t.Green != nil && t.Green.Declared {
		if t.Green.CertID != "" {
			// 绿通凭证齐全：当期免费，不分账；抽查不合格后由 audit 生成追缴单。
			res.GreenWaiverFen = q.TotalFen
			charged = 0
			alloc = []model.Allocation{}
			res.Flags = append(res.Flags, model.FlagGreenExempt)
		} else {
			res.Flags = append(res.Flags, model.FlagGreenCertMissing)
		}
	}
	res.ChargedFen = charged
	res.Allocations = alloc

	sum := int64(0)
	for _, a := range alloc {
		sum += a.AmountFen
	}
	res.Reconciled = sum == charged
}

func (s *Service) buildClaim(t model.Trip, v model.Vehicle, res *model.TripResult) *model.Claim {
	cl := &model.Claim{
		ID:              "CLM-" + t.ID,
		TripID:          t.ID,
		Kind:            "voucher_adjustment",
		Status:          "pending_verification",
		VoucherID:       t.Voucher.ID,
		CurrentDecision: res.Decision,
		CurrentFen:      res.ChargedFen,
		Note:            t.Voucher.Note,
	}
	if len(t.Voucher.ClaimedPath) > 0 {
		cl.ClaimedPath = append([]string(nil), t.Voucher.ClaimedPath...)
		if p, err := s.g.PathFromNodes(t.Voucher.ClaimedPath); err == nil {
			if q, err := toll.Quote(s.g, v, p); err == nil {
				cl.ClaimedFen = q.TotalFen
				cl.AdjustmentFen = q.TotalFen - res.ChargedFen
			}
		}
	}
	return cl
}

func candidateViews(cands []*reconstruct.Candidate) []model.CandidateView {
	views := make([]model.CandidateView, 0, len(cands))
	for i, c := range cands {
		view := model.CandidateView{
			Rank:  i + 1,
			Path:  append([]string(nil), c.Path.Nodes...),
			Links: append([]string(nil), c.Path.Links...),
			Score: c.Score,
		}
		if c.Quote != nil {
			view.FeeFen = c.Quote.TotalFen
			view.Allocations = c.Quote.Allocations
		}
		views = append(views, view)
	}
	return views
}

// pairMinFee 计算同一出入口对在无门架观测约束下、该车型的最小路径费
// （即「多条路线时按最小费额兜底」的法定基准）。
func (s *Service) pairMinFee(v model.Vehicle, entry, exit string) int64 {
	cands, err := reconstruct.Generate(s.g, entry, exit, nil)
	if err != nil {
		return 0
	}
	min := int64(0)
	first := true
	for _, c := range cands {
		q, err := toll.Quote(s.g, v, c.Path)
		if err != nil {
			continue
		}
		if first || q.TotalFen < min {
			min = q.TotalFen
			first = false
		}
	}
	return min
}

// normalizeVehicle 在 CarClass 缺省时按座位数推断客车分类。
func normalizeVehicle(v model.Vehicle) model.Vehicle {
	if v.Kind == "" {
		v.Kind = model.KindPassenger
	}
	if v.Kind == model.KindPassenger && v.CarClass == 0 && v.Seats > 0 {
		switch {
		case v.Seats <= 9:
			v.CarClass = 1
		case v.Seats <= 19:
			v.CarClass = 2
		case v.Seats <= 39:
			v.CarClass = 3
		default:
			v.CarClass = 4
		}
	}
	return v
}

func validateBilling(v model.Vehicle) error {
	switch v.Kind {
	case model.KindPassenger:
		if v.CarClass < 1 || v.CarClass > 4 {
			return fmt.Errorf("客车车型分类缺失或非法（car_class=%d, seats=%d），缺少计费要素，挂起待补", v.CarClass, v.Seats)
		}
	case model.KindTruck:
		if v.Axles < 2 {
			return fmt.Errorf("货车轴数缺失（axles=%d），无法按轴型费率计费，挂起待补（入口称重/车型数据未上传）", v.Axles)
		}
		if v.TotalWeightT <= 0 {
			return fmt.Errorf("货车总重缺失（total_weight_t=%v），无法按总重计重，挂起待补", v.TotalWeightT)
		}
	default:
		return fmt.Errorf("未知车辆类型 %q", v.Kind)
	}
	return nil
}
