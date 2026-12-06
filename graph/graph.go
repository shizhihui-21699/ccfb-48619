// Package graph 把 model.Network 构建为无向加权图，提供邻接查询、
// 节点序列→路径校验以及简单路径枚举（供漏读路径还原使用）。
package graph

import (
	"fmt"
	"sort"

	"tollclear/model"
)

// Arc 是有向邻接边（每条无向 Link 展开为两个 Arc）。
type Arc struct {
	To      string
	LinkID  string
	OwnerID string
	LengthM int
}

// Graph 是清分用路网图。
type Graph struct {
	net    *model.Network
	nodes  map[string]model.Node
	owners map[string]model.Owner
	links  map[string]model.Link
	adj    map[string][]Arc
}

// Build 校验拓扑并构建图。
func Build(net *model.Network) (*Graph, error) {
	if net == nil {
		return nil, fmt.Errorf("network 为空")
	}
	g := &Graph{
		net:    net,
		nodes:  make(map[string]model.Node, len(net.Nodes)),
		owners: make(map[string]model.Owner, len(net.Owners)),
		links:  make(map[string]model.Link, len(net.Links)),
		adj:    make(map[string][]Arc, len(net.Nodes)),
	}
	for _, n := range net.Nodes {
		if n.ID == "" {
			return nil, fmt.Errorf("存在空 ID 节点")
		}
		if _, dup := g.nodes[n.ID]; dup {
			return nil, fmt.Errorf("节点 ID 重复: %s", n.ID)
		}
		if n.Type != model.NodeStation && n.Type != model.NodeGantry {
			return nil, fmt.Errorf("节点 %s 类型非法: %q", n.ID, n.Type)
		}
		g.nodes[n.ID] = n
	}
	for _, o := range net.Owners {
		if o.ID == "" {
			return nil, fmt.Errorf("存在空 ID 业主")
		}
		if _, dup := g.owners[o.ID]; dup {
			return nil, fmt.Errorf("业主 ID 重复: %s", o.ID)
		}
		g.owners[o.ID] = o
	}
	for _, l := range net.Links {
		if l.ID == "" {
			return nil, fmt.Errorf("存在空 ID 区间")
		}
		if _, dup := g.links[l.ID]; dup {
			return nil, fmt.Errorf("区间 ID 重复: %s", l.ID)
		}
		if _, ok := g.nodes[l.From]; !ok {
			return nil, fmt.Errorf("区间 %s 的起点 %s 不在路网中", l.ID, l.From)
		}
		if _, ok := g.nodes[l.To]; !ok {
			return nil, fmt.Errorf("区间 %s 的终点 %s 不在路网中", l.ID, l.To)
		}
		if l.From == l.To {
			return nil, fmt.Errorf("区间 %s 自环", l.ID)
		}
		if _, ok := g.owners[l.OwnerID]; !ok {
			return nil, fmt.Errorf("区间 %s 的业主 %s 不存在", l.ID, l.OwnerID)
		}
		if l.LengthM <= 0 {
			return nil, fmt.Errorf("区间 %s 长度非法: %d", l.ID, l.LengthM)
		}
		g.links[l.ID] = l
		g.adj[l.From] = append(g.adj[l.From], Arc{To: l.To, LinkID: l.ID, OwnerID: l.OwnerID, LengthM: l.LengthM})
		g.adj[l.To] = append(g.adj[l.To], Arc{To: l.From, LinkID: l.ID, OwnerID: l.OwnerID, LengthM: l.LengthM})
	}
	return g, nil
}

// Network 返回原始路网。
func (g *Graph) Network() *model.Network { return g.net }

// Node 查询节点。
func (g *Graph) Node(id string) (model.Node, bool) { n, ok := g.nodes[id]; return n, ok }

// Owner 查询业主。
func (g *Graph) Owner(id string) (model.Owner, bool) { o, ok := g.owners[id]; return o, ok }

// Link 查询区间。
func (g *Graph) Link(id string) (model.Link, bool) { l, ok := g.links[id]; return l, ok }

// Adj 返回某节点的邻接弧。
func (g *Graph) Adj(id string) []Arc { return g.adj[id] }

// GantryCount 返回门架数量。
func (g *Graph) GantryCount() int {
	n := 0
	for _, nd := range g.nodes {
		if nd.Type == model.NodeGantry {
			n++
		}
	}
	return n
}

// linkBetween 返回两节点之间的区间（无向）。
func (g *Graph) linkBetween(a, b string) (model.Link, bool) {
	for _, arc := range g.adj[a] {
		if arc.To == b {
			return g.links[arc.LinkID], true
		}
	}
	return model.Link{}, false
}

// PathFromNodes 把节点序列校验并转换为 Path（同时解析出经过的 Link）。
func (g *Graph) PathFromNodes(ids []string) (model.Path, error) {
	if len(ids) < 2 {
		return model.Path{}, fmt.Errorf("路径至少包含两个节点")
	}
	p := model.Path{Nodes: append([]string(nil), ids...)}
	for i := 0; i+1 < len(ids); i++ {
		l, ok := g.linkBetween(ids[i], ids[i+1])
		if !ok {
			return model.Path{}, fmt.Errorf("节点 %s 与 %s 之间没有直接区间", ids[i], ids[i+1])
		}
		p.Links = append(p.Links, l.ID)
	}
	return p, nil
}

// PathLengthM 返回路径总长度（米）。
func (g *Graph) PathLengthM(p model.Path) int {
	total := 0
	for _, id := range p.Links {
		if l, ok := g.links[id]; ok {
			total += l.LengthM
		}
	}
	return total
}

// EnumOptions 控制简单路径枚举上限。
type EnumOptions struct {
	// MaxPaths 最多返回多少条（按长度升序截断前 N 条）。
	MaxPaths int
	// MaxNodes 单条路径最大节点数，防止异常拓扑下搜索爆炸。
	MaxNodes int
}

// SimplePaths 枚举 from→to 的所有简单路径（DFS），结果按长度升序。
// 路网为稀疏高速拓扑（约 40 节点），单锚点区间内路径数量很小。
func (g *Graph) SimplePaths(from, to string, opt EnumOptions) [][]string {
	if _, ok := g.nodes[from]; !ok {
		return nil
	}
	if _, ok := g.nodes[to]; !ok {
		return nil
	}
	if opt.MaxPaths <= 0 {
		opt.MaxPaths = 64
	}
	if opt.MaxNodes <= 0 {
		opt.MaxNodes = 24
	}
	var results [][]string
	visited := make(map[string]bool, len(g.nodes))
	visited[from] = true

	var dfs func(cur string, path []string)
	dfs = func(cur string, path []string) {
		if len(results) >= opt.MaxPaths {
			return
		}
		if cur == to {
			results = append(results, append([]string(nil), path...))
			return
		}
		if len(path) >= opt.MaxNodes {
			return
		}
		// 邻接按 Link 在输入中的顺序，稳定可复现。
		for _, arc := range g.adj[cur] {
			if visited[arc.To] {
				continue
			}
			visited[arc.To] = true
			dfs(arc.To, append(path, arc.To))
			visited[arc.To] = false
			if len(results) >= opt.MaxPaths {
				return
			}
		}
	}
	dfs(from, []string{from})

	sort.SliceStable(results, func(i, j int) bool {
		return g.nodePathLength(results[i]) < g.nodePathLength(results[j])
	})
	return results
}

func (g *Graph) nodePathLength(nodes []string) int {
	total := 0
	for i := 0; i+1 < len(nodes); i++ {
		if l, ok := g.linkBetween(nodes[i], nodes[i+1]); ok {
			total += l.LengthM
		}
	}
	return total
}
