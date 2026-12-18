// gallery_lineage.go 实现画廊作品衍生谱系家族提取（FamilyOf）与深度优先拓扑排序（OrderLineageFamily）。
package image

import (
	"sort"
	"strings"
	"time"
)

// FamilyNode 描述谱系图中的单个图片节点。
type FamilyNode struct {
	ID      string
	At      time.Time
	Index   int
	Parents []string
}

func compareFamilyNode(a, b FamilyNode) int {
	if a.At.Before(b.At) {
		return -1
	}
	if a.At.After(b.At) {
		return 1
	}
	if a.Index != b.Index {
		if a.Index < b.Index {
			return -1
		}
		return 1
	}
	return strings.Compare(a.ID, b.ID)
}

func cloneFamilyNode(n FamilyNode) FamilyNode {
	out := n
	if len(n.Parents) > 0 {
		out.Parents = append([]string(nil), n.Parents...)
	}
	return out
}

// FamilyOf 从全量谱系节点中提取与目标 ID 连通的整个家族，按时间与批次顺序升序返回。
func FamilyOf(id string, nodes map[string]FamilyNode) []FamilyNode {
	if _, ok := nodes[id]; !ok {
		return nil
	}
	children := make(map[string][]string, len(nodes))
	for _, node := range nodes {
		for _, parent := range node.Parents {
			children[parent] = append(children[parent], node.ID)
		}
	}
	seen := map[string]bool{id: true}
	queue := []string{id}
	for len(queue) > 0 {
		cur := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		for _, next := range nodes[cur].Parents {
			if !seen[next] {
				if _, exists := nodes[next]; exists {
					seen[next] = true
					queue = append(queue, next)
				}
			}
		}
		for _, next := range children[cur] {
			if !seen[next] {
				if _, exists := nodes[next]; exists {
					seen[next] = true
					queue = append(queue, next)
				}
			}
		}
	}
	family := make([]FamilyNode, 0, len(seen))
	for memberID := range seen {
		family = append(family, cloneFamilyNode(nodes[memberID]))
	}
	sort.Slice(family, func(i, j int) bool {
		return compareFamilyNode(family[i], family[j]) < 0
	})
	return family
}

// OrderLineageFamily 按深度优先拓扑顺序排列单个家族节点（多父合流等待全部父节点出现），
// 为详情 RPC 的家族窗口截取与有向边构建提供确定性节点顺序。
func OrderLineageFamily(family []FamilyNode) []FamilyNode {
	members := make(map[string]FamilyNode, len(family))
	for _, node := range family {
		members[node.ID] = cloneFamilyNode(node)
	}
	parentsOf := func(node FamilyNode) []string {
		if len(node.Parents) == 0 {
			return nil
		}
		seen := make(map[string]bool, len(node.Parents))
		out := make([]string, 0, len(node.Parents))
		for _, p := range node.Parents {
			if p == node.ID || seen[p] {
				continue
			}
			if _, ok := members[p]; !ok {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
		return out
	}

	children := make(map[string][]FamilyNode, len(family))
	for _, node := range family {
		for _, p := range parentsOf(node) {
			children[p] = append(children[p], members[node.ID])
		}
	}
	for parentID := range children {
		list := children[parentID]
		sort.Slice(list, func(i, j int) bool {
			return compareFamilyNode(list[i], list[j]) < 0
		})
		children[parentID] = list
	}

	sortedFamily := make([]FamilyNode, 0, len(family))
	for _, node := range family {
		sortedFamily = append(sortedFamily, members[node.ID])
	}
	sort.Slice(sortedFamily, func(i, j int) bool {
		return compareFamilyNode(sortedFamily[i], sortedFamily[j]) < 0
	})

	order := make([]FamilyNode, 0, len(family))
	seen := make(map[string]bool, len(family))
	visit := func(start FamilyNode) {
		// 使用显式栈防止深链路递归爆栈；子节点逆序压栈使最早分支先展开。
		stack := []FamilyNode{start}
		for len(stack) > 0 {
			node := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if seen[node.ID] {
				continue
			}
			seen[node.ID] = true
			order = append(order, node)
			var ready []FamilyNode
			for _, child := range children[node.ID] {
				if seen[child.ID] {
					continue
				}
				allReady := true
				for _, p := range parentsOf(child) {
					if !seen[p] {
						allReady = false
						break
					}
				}
				if allReady {
					ready = append(ready, child)
				}
			}
			for i := len(ready) - 1; i >= 0; i-- {
				stack = append(stack, ready[i])
			}
		}
	}
	for _, node := range sortedFamily {
		if len(parentsOf(node)) == 0 {
			visit(node)
		}
	}
	// 极端异常环兜底：保证所有家族成员都被列出而不丢失。
	for _, node := range sortedFamily {
		visit(node)
	}
	return order
}
