// Package api 提供清分服务的 HTTP 接口（标准库 net/http，无第三方依赖）。
package api

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"tollclear/audit"
	"tollclear/clear"
	"tollclear/model"
)

// Server 是清分 HTTP 服务。
type Server struct {
	svc      *clear.Service
	net      *model.Network
	trips    []model.Trip
	auditCfg audit.Config

	mu   sync.Mutex
	last *model.DailyReport
}

// New 创建 API 服务。trips 为启动时载入的当日批次（/v1/daily/run 默认使用）。
func New(svc *clear.Service, net *model.Network, trips []model.Trip, auditCfg audit.Config) *Server {
	return &Server{svc: svc, net: net, trips: trips, auditCfg: auditCfg}
}

// Handler 构建路由。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /v1/network", s.handleNetwork)
	mux.HandleFunc("POST /v1/trips/clear", s.handleClearTrip)
	mux.HandleFunc("POST /v1/daily/run", s.handleDailyRun)
	mux.HandleFunc("GET /v1/settlement/latest", s.handleLatest)
	return logRequests(mux)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"service": "tollclear",
		"time":    time.Now().Format(time.RFC3339),
	})
}

func (s *Server) handleNetwork(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"network":    s.net.Name,
		"nodes":      len(s.net.Nodes),
		"gantries":   s.svc.Graph().GantryCount(),
		"links":      len(s.net.Links),
		"owners":     len(s.net.Owners),
		"owner_list": s.net.Owners,
	})
}

func (s *Server) handleClearTrip(w http.ResponseWriter, r *http.Request) {
	var t model.Trip
	if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
		writeError(w, http.StatusBadRequest, "请求体不是合法的 Trip JSON: "+err.Error())
		return
	}
	if t.ID == "" || t.EntryStation == "" || t.ExitStation == "" {
		writeError(w, http.StatusBadRequest, "Trip 必须包含 id/entry_station/exit_station")
		return
	}
	res := s.svc.ClearTrip(t)
	writeJSON(w, http.StatusOK, res)
}

type dailyRunRequest struct {
	Date      string `json:"date"`
	UseLoaded bool   `json:"use_loaded"` // 默认 true：使用启动载入的批次
}

func (s *Server) handleDailyRun(w http.ResponseWriter, r *http.Request) {
	var req dailyRunRequest
	// 空 body 也合法。
	_ = json.NewDecoder(r.Body).Decode(&req)
	date := req.Date
	if date == "" {
		date = time.Now().Format("2006-01-02")
	}
	now := time.Now().Format(time.RFC3339)
	rep := s.svc.RunDaily(date, now, s.trips, s.auditCfg)

	s.mu.Lock()
	s.last = rep
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleLatest(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last == nil {
		writeError(w, http.StatusNotFound, "尚无运行过的日清算报告，请先 POST /v1/daily/run")
		return
	}
	writeJSON(w, http.StatusOK, s.last)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func logRequests(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r)
	})
}
