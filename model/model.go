// Package model 定义高速公路联网清分服务的领域模型。
//
// 金额一律使用 int64 且单位为「分」，全程不使用浮点参与金额计算
// （计重附加等少量浮点中间值在边费层面四舍五入到分）。
package model

// ---------- 路网拓扑 ----------

type NodeType string

const (
	// NodeStation 收费站：车辆入口/出口，也是路径锚点。
	NodeStation NodeType = "station"
	// NodeGantry 门架：布设的收费/识别门架，漏读发生在这类节点上。
	NodeGantry NodeType = "gantry"
)

// Node 是路网中的计费点：收费站或门架。
type Node struct {
	ID   string   `json:"id"`
	Type NodeType `json:"type"`
	Name string   `json:"name"`
	// ReadProb 门架单次识别成功概率（漏读模型参数）。
	// 0 或越界时由还原器取默认值 0.9。
	ReadProb float64 `json:"read_prob,omitempty"`
}

// Owner 是路段业主（清分收款方），同时持有该业主所辖路段适用的费率卡。
type Owner struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// CarFenPerKM 客车费率：客车车型分类(1-4类) -> 每公里费率（分）。
	CarFenPerKM map[int]int `json:"car_fen_per_km"`
	// TruckAxleFenPerKM 货车轴型基础费率：轴数(2..6，6 轴及以上归 6) -> 每公里费率（分）。
	TruckAxleFenPerKM map[int]int `json:"truck_axle_fen_per_km"`
	// WeightRefTonsByAxle 各轴型对应的计重参考总重（吨），超出部分计重附加。
	WeightRefTonsByAxle map[int]float64 `json:"weight_ref_tons_by_axle"`
	// WeightFenPerTonKM 超出参考重量后，每吨每公里的计重附加（分）。
	WeightFenPerTonKM int `json:"weight_fen_per_ton_km"`
}

// Link 是两个相邻计费点之间的计费区间（无向，双向通行）。
// 每个区间属于唯一一个路段业主，区间费按该业主费率卡计算。
type Link struct {
	ID      string `json:"id"`
	From    string `json:"from"`
	To      string `json:"to"`
	OwnerID string `json:"owner_id"`
	// LengthM 区间长度（米），用整数避免公里浮点误差。
	LengthM int `json:"length_m"`
}

// Network 是输入的路网拓扑 + 费率体系。
type Network struct {
	Name   string  `json:"name"`
	Region string  `json:"region,omitempty"`
	Nodes  []Node  `json:"nodes"`
	Links  []Link  `json:"links"`
	Owners []Owner `json:"owners"`
}

// ---------- 车辆与通行记录 ----------

type VehicleKind string

const (
	KindPassenger VehicleKind = "passenger" // 客车
	KindTruck     VehicleKind = "truck"     // 货车
)

// Vehicle 车辆计费要素。客车用 CarClass(1-4)，货车用 Axles + TotalWeightT。
type Vehicle struct {
	Plate        string      `json:"plate"`
	Kind         VehicleKind `json:"kind"`
	CarClass     int         `json:"car_class,omitempty"`      // 客车分类 1-4
	Seats        int         `json:"seats,omitempty"`          // 座位数（CarClass 缺省时可推断）
	Axles        int         `json:"axles,omitempty"`          // 货车轴数
	TotalWeightT float64     `json:"total_weight_t,omitempty"` // 货车总重（吨）
}

// GantryRead 是一条门架识别记录。切片顺序即车辆通行顺序（按上报时间排序后）。
type GantryRead struct {
	GantryID string `json:"gantry_id"`
	Time     string `json:"time,omitempty"`
	// Confidence 识别置信度（预留）。
	Confidence float64 `json:"confidence,omitempty"`
}

type VoucherStatus string

const (
	VoucherVerified VoucherStatus = "verified" // 凭证已核验，可改路径
	VoucherPending  VoucherStatus = "pending"  // 凭证待核验：先按兜底清分，挂差异台账
	VoucherRejected VoucherStatus = "rejected" // 凭证被驳回
)

// Voucher 是车主提供的路径凭证（通行券、ETC 流水、视频截图、申诉材料等）。
type Voucher struct {
	ID     string        `json:"id"`
	Type   string        `json:"type"`
	Status VoucherStatus `json:"status"`
	// ClaimedPath 凭证主张的完整节点序列（站点/门架 ID）。
	ClaimedPath []string `json:"claimed_path,omitempty"`
	Note        string   `json:"note,omitempty"`
	VerifiedBy  string   `json:"verified_by,omitempty"`
	VerifiedAt  string   `json:"verified_at,omitempty"`
}

type SpotCheckResult string

const (
	SpotPass SpotCheckResult = "pass" // 抽查合格
	SpotFail SpotCheckResult = "fail" // 抽查不合格，触发追缴
)

// SpotCheck 是事后抽查结论（由路检/稽核系统回填）。
type SpotCheck struct {
	Result    SpotCheckResult `json:"result"`
	Reason    string          `json:"reason,omitempty"`
	Inspector string          `json:"inspector,omitempty"`
	At        string          `json:"at,omitempty"`
}

// GreenChannel 鲜活农产品运输（绿通）申报与抽查信息。
type GreenChannel struct {
	Declared  bool       `json:"declared"`
	CertID    string     `json:"cert_id,omitempty"`    // 绿通通行证/预约单号
	Cargo     string     `json:"cargo,omitempty"`      // 申报货物
	SpotCheck *SpotCheck `json:"spot_check,omitempty"` // 事后抽查结论
}

// Trip 是一笔出入口通行记录及其沿途门架流水。
type Trip struct {
	ID           string        `json:"id"`
	Date         string        `json:"date"`
	EntryStation string        `json:"entry_station"`
	ExitStation  string        `json:"exit_station"`
	Vehicle      Vehicle       `json:"vehicle"`
	Reads        []GantryRead  `json:"reads"`
	Voucher      *Voucher      `json:"voucher,omitempty"`
	Green        *GreenChannel `json:"green,omitempty"`
	Note         string        `json:"note,omitempty"`
}

// ---------- 路径与计费结果 ----------

// Path 是还原出的行驶路径：Nodes 为计费点序列，Links 为对应区间序列。
type Path struct {
	Nodes []string `json:"nodes"`
	Links []string `json:"links"`
}

// Allocation 是一笔费用向某业主的清分分账。
type Allocation struct {
	OwnerID   string `json:"owner_id"`
	OwnerName string `json:"owner_name"`
	AmountFen int64  `json:"amount_fen"`
}

// EdgeFee 是单个计费区间的计费明细。
type EdgeFee struct {
	LinkID         string `json:"link_id"`
	OwnerID        string `json:"owner_id"`
	LengthM        int    `json:"length_m"`
	BaseFen        int64  `json:"base_fen"`
	WeightExtraFen int64  `json:"weight_extra_fen,omitempty"`
	FeeFen         int64  `json:"fee_fen"`
}

// TollQuote 是一条路径在给定车辆下的完整报价。
type TollQuote struct {
	TotalFen    int64        `json:"total_fen"`
	EdgeFees    []EdgeFee    `json:"edge_fees"`
	Allocations []Allocation `json:"allocations"`
}

// ---------- 裁决与清分结果 ----------

type Decision string

const (
	// DecisionEvidence 凭证核验通过，按凭证路径清分。
	DecisionEvidence Decision = "evidence_override"
	// DecisionReconstruct 门架记录 + 漏读模型高置信还原。
	DecisionReconstruct Decision = "reconstructed"
	// DecisionMinFare 多路径无法唯一确定，按最小费额兜底。
	DecisionMinFare Decision = "min_fare_fallback"
)

const (
	StatusSettled   = "settled"   // 已清分（含绿通免费）
	StatusSuspended = "suspended" // 挂起待人工/补数据
)

// 结果标记。
const (
	FlagMinFareFallback  = "min_fare_fallback"
	FlagEvidenceOverride = "evidence_override"
	FlagGreenExempt      = "green_exempt"
	FlagGreenCertMissing = "green_cert_missing"
	FlagMissedReads      = "missed_reads_filled"
	FlagLowConfidence    = "low_confidence"
)

// CandidateView 是候选路径在报告中的精简视图。
type CandidateView struct {
	Rank        int          `json:"rank"`
	Path        []string     `json:"path"`
	Links       []string     `json:"links"`
	Score       float64      `json:"score"`
	FeeFen      int64        `json:"fee_fen"`
	Allocations []Allocation `json:"allocations"`
}

// Claim 是凭证引发的差异调整台账（待核验/已批准/已驳回）。
type Claim struct {
	ID              string   `json:"id"`
	TripID          string   `json:"trip_id"`
	Kind            string   `json:"kind"` // voucher_adjustment
	Status          string   `json:"status"`
	VoucherID       string   `json:"voucher_id"`
	CurrentDecision Decision `json:"current_decision"`
	CurrentFen      int64    `json:"current_fen"`
	ClaimedPath     []string `json:"claimed_path,omitempty"`
	ClaimedFen      int64    `json:"claimed_fen,omitempty"`
	// AdjustmentFen 车主主张路径相对当前清分的费额差（正=应补收）。
	AdjustmentFen int64  `json:"adjustment_fen,omitempty"`
	Note          string `json:"note,omitempty"`
}

// RecoveryOrder 是绿通抽查不合格后的追缴单。
type RecoveryOrder struct {
	ID          string       `json:"id"`
	TripID      string       `json:"trip_id"`
	Kind        string       `json:"kind"`
	Reason      string       `json:"reason"`
	AmountFen   int64        `json:"amount_fen"`
	Allocations []Allocation `json:"allocations"`
	Status      string       `json:"status"` // issued
	Inspector   string       `json:"inspector,omitempty"`
	CreatedAt   string       `json:"created_at"`
}

// TripResult 是单笔通行的清分结果。
type TripResult struct {
	TripID string `json:"trip_id"`
	Date   string `json:"date"`
	Plate  string `json:"plate"`

	Status   string   `json:"status"`
	Decision Decision `json:"decision,omitempty"`

	SelectedPath *Path `json:"selected_path,omitempty"`

	CandidateCount int     `json:"candidate_count"`
	Confidence     float64 `json:"confidence,omitempty"`
	Ambiguous      bool    `json:"ambiguous,omitempty"`

	// FilledGantryIDs 还原过程中补出的漏读门架。
	FilledGantryIDs []string `json:"filled_gantry_ids,omitempty"`

	Quote *TollQuote `json:"quote,omitempty"`
	// ChargedFen 本笔实际计入清分的金额（绿通免费时为 0）。
	ChargedFen int64 `json:"charged_fen"`
	// Allocations 实际向各业主的分账（与 ChargedFen 守恒）。
	Allocations []Allocation `json:"allocations"`

	GreenWaiverFen int64 `json:"green_waiver_fen,omitempty"`
	// OverrideAdjustmentFen 凭证改道相对最小费额兜底的费额差。
	OverrideAdjustmentFen int64    `json:"override_adjustment_fen,omitempty"`
	Flags                 []string `json:"flags"`

	SuspenseReason string          `json:"suspense_reason,omitempty"`
	Candidates     []CandidateView `json:"candidates,omitempty"`

	Claim    *Claim         `json:"claim,omitempty"`
	Recovery *RecoveryOrder `json:"recovery,omitempty"`

	// Reconciled 本笔分账是否与应收守恒。
	Reconciled bool `json:"reconciled"`
}

// ---------- 抽查与日报 ----------

type AuditFinding struct {
	TripID      string `json:"trip_id"`
	GreenCertID string `json:"green_cert_id,omitempty"`
	Sampled     bool   `json:"sampled"`
	// Verdict: pass | fail | pending
	Verdict    string `json:"verdict"`
	Reason     string `json:"reason,omitempty"`
	Inspector  string `json:"inspector,omitempty"`
	RecoveryID string `json:"recovery_id,omitempty"`
}

type AuditReport struct {
	Date             string          `json:"date"`
	SampleRate       float64         `json:"sample_rate"`
	Seed             int64           `json:"seed"`
	ForceTripIDs     []string        `json:"force_trip_ids,omitempty"`
	GreenTripCount   int             `json:"green_trip_count"`
	SampledCount     int             `json:"sampled_count"`
	Findings         []AuditFinding  `json:"findings"`
	Recoveries       []RecoveryOrder `json:"recoveries"`
	TotalRecoveryFen int64           `json:"total_recovery_fen"`
}

type OwnerSettlement struct {
	OwnerID      string `json:"owner_id"`
	OwnerName    string `json:"owner_name"`
	NormalFen    int64  `json:"normal_toll_fen"`
	RecoveryFen  int64  `json:"recovery_fen"`
	TotalFen     int64  `json:"total_fen"`
	SettledTrips int    `json:"settled_trips"`
}

type Reconciliation struct {
	TripCount        int   `json:"trip_count"`
	SettledTripCount int   `json:"settled_trip_count"`
	SuspendedCount   int   `json:"suspended_count"`
	ChargedTollFen   int64 `json:"charged_toll_fen"`
	AllocatedTollFen int64 `json:"allocated_toll_fen"`
	GreenWaiverFen   int64 `json:"green_waiver_fen"`
	RecoveryFen      int64 `json:"recovery_fen"`
	GrandClearingFen int64 `json:"grand_clearing_fen"`
	Balanced         bool  `json:"balanced"`
}

// DailyReport 是一个清算日的完整清分报告。
type DailyReport struct {
	Date           string            `json:"date"`
	GeneratedAt    string            `json:"generated_at"`
	NetworkName    string            `json:"network_name"`
	PolicyMode     string            `json:"policy_mode"`
	TripCount      int               `json:"trip_count"`
	Results        []TripResult      `json:"results"`
	OwnerSummary   []OwnerSettlement `json:"owner_summary"`
	Claims         []Claim           `json:"claims"`
	Audit          *AuditReport      `json:"audit,omitempty"`
	Reconciliation Reconciliation    `json:"reconciliation"`
}
