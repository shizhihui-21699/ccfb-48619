package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"tollclear/api"
	"tollclear/audit"
	"tollclear/clear"
	"tollclear/model"
	"tollclear/reconstruct"
	"tollclear/testutil"
)

func setupServer(t *testing.T) (*httptest.Server, *api.Server) {
	t.Helper()
	net := testutil.DemoNetwork(t)
	trips := testutil.DemoTrips(t)
	svc, err := clear.New(net, reconstruct.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	srv := api.New(svc, net, trips, audit.Config{Rate: 0})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, srv
}

func TestHealthAndNetwork(t *testing.T) {
	ts, _ := setupServer(t)

	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("healthz 状态 = %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp, err = http.Get(ts.URL + "/v1/network")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var info struct {
		Gantries int `json:"gantries"`
		Nodes    int `json:"nodes"`
		Links    int `json:"links"`
		Owners   int `json:"owners"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	if info.Gantries != 32 || info.Nodes != 42 || info.Links != 43 || info.Owners != 5 {
		t.Errorf("路网概览异常: %+v", info)
	}
}

func TestClearTripEndpoint(t *testing.T) {
	ts, _ := setupServer(t)
	trips := testutil.DemoTrips(t)
	body, _ := json.Marshal(trips[0])

	resp, err := http.Post(ts.URL+"/v1/trips/clear", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("clear 状态 = %d", resp.StatusCode)
	}
	var res model.TripResult
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		t.Fatal(err)
	}
	if res.TripID != trips[0].ID || res.Status != model.StatusSettled || res.ChargedFen != 1105 {
		t.Errorf("单笔清分响应异常: %+v", res)
	}
}

func TestDailyRunAndLatest(t *testing.T) {
	ts, _ := setupServer(t)

	resp, err := http.Post(ts.URL+"/v1/daily/run", "application/json",
		bytes.NewReader([]byte(`{"date":"2026-12-07"}`)))
	if err != nil {
		t.Fatal(err)
	}
	var rep model.DailyReport
	if err := json.NewDecoder(resp.Body).Decode(&rep); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || rep.TripCount != 14 || !rep.Reconciliation.Balanced {
		t.Fatalf("日清算响应异常: status=%d trips=%d balanced=%v",
			resp.StatusCode, rep.TripCount, rep.Reconciliation.Balanced)
	}

	resp2, err := http.Get(ts.URL + "/v1/settlement/latest")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != 200 {
		t.Fatalf("latest 状态 = %d", resp2.StatusCode)
	}
}

func TestClearTripBadRequest(t *testing.T) {
	ts, _ := setupServer(t)
	resp, err := http.Post(ts.URL+"/v1/trips/clear", "application/json",
		bytes.NewReader([]byte(`{"entry_station":"S01"}`)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("缺少 id 应返回 400，实际 %d", resp.StatusCode)
	}
}
