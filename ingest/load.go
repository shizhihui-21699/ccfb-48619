// Package ingest 负责从 JSON 文件加载路网与通行记录，并做基础校验。
package ingest

import (
	"encoding/json"
	"fmt"
	"os"

	"tollclear/model"
)

// LoadNetwork 读取并反序列化路网 JSON。拓扑引用完整性由 graph.Build 校验。
func LoadNetwork(path string) (*model.Network, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取路网文件 %s: %w", path, err)
	}
	var net model.Network
	if err := json.Unmarshal(b, &net); err != nil {
		return nil, fmt.Errorf("解析路网 JSON %s: %w", path, err)
	}
	if len(net.Nodes) == 0 || len(net.Links) == 0 || len(net.Owners) == 0 {
		return nil, fmt.Errorf("路网 %s 缺少节点/区间/业主数据", path)
	}
	return &net, nil
}

// LoadTrips 读取通行记录 JSON 数组。
func LoadTrips(path string) ([]model.Trip, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取通行记录文件 %s: %w", path, err)
	}
	var trips []model.Trip
	if err := json.Unmarshal(b, &trips); err != nil {
		return nil, fmt.Errorf("解析通行记录 JSON %s: %w", path, err)
	}
	seen := map[string]bool{}
	for i, t := range trips {
		if t.ID == "" {
			return nil, fmt.Errorf("第 %d 条通行记录缺少 id", i+1)
		}
		if seen[t.ID] {
			return nil, fmt.Errorf("通行记录 ID 重复: %s", t.ID)
		}
		seen[t.ID] = true
		if t.EntryStation == "" || t.ExitStation == "" {
			return nil, fmt.Errorf("通行记录 %s 缺少出入口站点", t.ID)
		}
	}
	return trips, nil
}
