// Package testutil 提供各包测试共用的演示数据加载助手。
// 所有被测包都位于模块根的一级子目录，因此相对路径 ../data 成立。
package testutil

import (
	"testing"

	"tollclear/ingest"
	"tollclear/model"
)

const (
	NetworkPath = "../data/network.json"
	TripsPath   = "../data/trips.json"
)

// DemoNetwork 加载并返回演示路网。
func DemoNetwork(t *testing.T) *model.Network {
	t.Helper()
	net, err := ingest.LoadNetwork(NetworkPath)
	if err != nil {
		t.Fatalf("加载演示路网失败: %v", err)
	}
	return net
}

// DemoTrips 加载演示通行记录。
func DemoTrips(t *testing.T) []model.Trip {
	t.Helper()
	trips, err := ingest.LoadTrips(TripsPath)
	if err != nil {
		t.Fatalf("加载演示通行记录失败: %v", err)
	}
	return trips
}

// TripByID 按 ID 查找车次，找不到则失败。
func TripByID(t *testing.T, trips []model.Trip, id string) model.Trip {
	t.Helper()
	for _, tr := range trips {
		if tr.ID == id {
			return tr
		}
	}
	t.Fatalf("测试数据中找不到车次 %s", id)
	return model.Trip{}
}
