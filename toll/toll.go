// Package toll 按业主费率卡计算一条路径上的通行费与业主分账。
//
// 计费规则（演示实现，规则集中在费率卡中，便于按省/业主调整）：
//   - 客车：按车型分类(1-4)取业主每公里费率；
//   - 货车：按轴数(2..6，6 轴及以上归 6)取轴型基础费率，
//     总重超过该轴型参考总重的部分，按「每吨每公里附加费率」计重加收；
//   - 每个计费区间单独四舍五入到分（half-up），区间费求和得到路径费。
package toll

import (
	"fmt"
	"math"

	"tollclear/graph"
	"tollclear/model"
)

// AxleKey 把实际轴数归一到费率卡的轴型键：2 轴以下按 2，6 轴及以上按 6。
func AxleKey(axles int) int {
	switch {
	case axles <= 2:
		return 2
	case axles >= 6:
		return 6
	default:
		return axles
	}
}

// Quote 计算车辆 v 沿路径 p 的区间明细与分账。
func Quote(g *graph.Graph, v model.Vehicle, p model.Path) (*model.TollQuote, error) {
	if g == nil {
		return nil, fmt.Errorf("graph 为空")
	}
	q := &model.TollQuote{EdgeFees: []model.EdgeFee{}, Allocations: []model.Allocation{}}
	ownerAmount := map[string]int64{}
	ownerOrder := []string{}

	for _, linkID := range p.Links {
		link, ok := g.Link(linkID)
		if !ok {
			return nil, fmt.Errorf("路径引用了不存在的区间 %s", linkID)
		}
		owner, ok := g.Owner(link.OwnerID)
		if !ok {
			return nil, fmt.Errorf("区间 %s 的业主 %s 不存在", linkID, link.OwnerID)
		}
		ef := model.EdgeFee{LinkID: link.ID, OwnerID: owner.ID, LengthM: link.LengthM}

		switch v.Kind {
		case model.KindPassenger:
			rate, ok := owner.CarFenPerKM[v.CarClass]
			if !ok || rate <= 0 {
				return nil, fmt.Errorf("业主 %s(%s) 缺少客车 %d 类费率", owner.ID, owner.Name, v.CarClass)
			}
			ef.BaseFen = roundFen(rate, link.LengthM)
			ef.FeeFen = ef.BaseFen

		case model.KindTruck:
			key := AxleKey(v.Axles)
			rate, ok := owner.TruckAxleFenPerKM[key]
			if !ok || rate <= 0 {
				return nil, fmt.Errorf("业主 %s(%s) 缺少 %d 轴货车费率", owner.ID, owner.Name, key)
			}
			ef.BaseFen = roundFen(rate, link.LengthM)

			var extra int64
			if v.TotalWeightT > 0 && owner.WeightFenPerTonKM > 0 {
				ref := owner.WeightRefTonsByAxle[key]
				if excess := v.TotalWeightT - ref; excess > 0 {
					// 附加费（分）= 附加费率(分/吨·公里) × 超出吨数 × 长度(公里)，四舍五入到分。
					extra = int64(math.Round(
						float64(owner.WeightFenPerTonKM) * excess * float64(link.LengthM) / 1000.0,
					))
				}
			}
			ef.WeightExtraFen = extra
			ef.FeeFen = ef.BaseFen + extra

		default:
			return nil, fmt.Errorf("未知车辆类型: %q", v.Kind)
		}

		q.EdgeFees = append(q.EdgeFees, ef)
		q.TotalFen += ef.FeeFen
		if _, seen := ownerAmount[owner.ID]; !seen {
			ownerOrder = append(ownerOrder, owner.ID)
		}
		ownerAmount[owner.ID] += ef.FeeFen
	}

	for _, oid := range ownerOrder {
		o, _ := g.Owner(oid)
		q.Allocations = append(q.Allocations, model.Allocation{
			OwnerID:   oid,
			OwnerName: o.Name,
			AmountFen: ownerAmount[oid],
		})
	}
	return q, nil
}

// roundFen 把「费率(分/公里) × 长度(米)」四舍五入到分（正数 half-up）。
//
//	fee = rate * lengthM / 1000，以千分之一分为最小精度做整数舍入：
//	(rate*lengthM + 500) / 1000 即四舍五入到整数分。
func roundFen(rateFenPerKM int, lengthM int) int64 {
	raw := int64(rateFenPerKM) * int64(lengthM)
	return (raw + 500) / 1000
}
