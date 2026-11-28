// Package layout 按仓库网格尺寸，用启发式规则自动规划地堆区（FLOOR）
// 与高架区（RACK）巷道的点位，并保证规划出的库位从出入口可达。
//
// 规划思路：
//   - 留出纵向主通道（x=0 列）与横向主/次通道（首尾行、每隔四行一条）；
//   - 内部按等间隔列布置高架巷道，相邻巷道南北向单行方向交替；
//   - 其余可存放格点划为地堆区，双向通行、优先级更高；
//   - 生成后做一次连通性自检，不可达的高架位降级为地堆区。
package layout

import (
	"fmt"

	"wms/backend/internal/model"
)

// 通行方向枚举（与 route 包保持一致）。
const (
	dirBidirectional = "BIDIRECTIONAL"
	dirNorthToSouth  = "NORTH_TO_SOUTH"
	dirSouthToNorth  = "SOUTH_TO_NORTH"
	dirEastToWest    = "EAST_TO_WEST"
	dirWestToEast    = "WEST_TO_EAST"
)

// minRackHeight 布置高架巷道所需的最小高度，过小的仓库只划地堆区。
const minRackHeight = 6

// Plan 根据网格尺寸与出入口坐标生成建议库位布局。返回的库位不含库存，
// 库存由持久化层按规则预置。
func Plan(width, height, startX, startY int) []model.Location {
	if width <= 0 || height <= 0 {
		return nil
	}

	// 横向通道行：首行、末行为主通道；高度足够时每隔四行留一条次通道。
	isAisleRow := func(y int) bool {
		if y == 0 || y == height-1 {
			return true
		}
		return height >= 8 && y%4 == 3
	}

	rackCols := rackColumnSet(width)
	locs := make([]model.Location, 0, width*height)

	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			// 纵向主通道与横向通道留空，作为通行空间。
			if x == 0 || isAisleRow(y) {
				continue
			}
			loc := model.Location{X: x, Y: y, Inventory: map[string]int{}}
			if rackIdx, ok := rackCols[x]; ok && height >= minRackHeight {
				// 高架巷道：相邻列方向交替，单向南北通行。
				dir := dirNorthToSouth
				if rackIdx%2 == 1 {
					dir = dirSouthToNorth
				}
				loc.StorageType = "RACK"
				loc.AisleID = fmt.Sprintf("A%02d", x)
				loc.Direction = dir
				loc.PickingPriority = 5
			} else {
				// 地堆区：双向通行，拣料优先级更高。
				loc.StorageType = "FLOOR"
				loc.Direction = dirBidirectional
				loc.PickingPriority = 10
			}
			locs = append(locs, loc)
		}
	}

	ensureReachable(width, height, startX, startY, locs)
	return locs
}

// rackColumnSet 计算高架巷道所在列，返回 列号 -> 巷道序号（从 0 起）。
// 从第 2 列起每隔一列布置一条巷道，右侧保留可穿行空间。
func rackColumnSet(width int) map[int]int {
	set := map[int]int{}
	for x, idx := 2, 0; x < width; x += 2 {
		set[x] = idx
		idx++
	}
	return set
}

// planCell 是连通性自检使用的格点属性。
type planCell struct {
	typ string
	dir string
}

// ensureReachable 从出入口做 BFS 连通性检查；不可达的高架位降级为地堆区，
// 避免出现被单行道或通道隔断、拣料车无法到达的库位。
func ensureReachable(width, height, sx, sy int, locs []model.Location) {
	if sx < 0 || sy < 0 || sx >= width || sy >= height {
		return
	}
	cells := make([]planCell, width*height)
	for i := range locs {
		l := &locs[i]
		cells[l.Y*width+l.X] = planCell{typ: l.StorageType, dir: l.Direction}
	}

	visited := make([]bool, width*height)
	start := sy*width + sx
	visited[start] = true
	queue := []int{start}
	dirs := [4][2]int{{0, 1}, {0, -1}, {-1, 0}, {1, 0}}

	for head := 0; head < len(queue); head++ {
		cur := queue[head]
		cx, cy := cur%width, cur/width
		for _, d := range dirs {
			nx, ny := cx+d[0], cy+d[1]
			if nx < 0 || ny < 0 || nx >= width || ny >= height {
				continue
			}
			ni := ny*width + nx
			if visited[ni] {
				continue
			}
			if canMove(cells[cur], cells[ni], d) {
				visited[ni] = true
				queue = append(queue, ni)
			}
		}
	}

	for i := range locs {
		l := &locs[i]
		if visited[l.Y*width+l.X] || l.StorageType != "RACK" {
			continue
		}
		// 不可达高架位降级为双向地堆区。
		l.StorageType = "FLOOR"
		l.AisleID = ""
		l.Direction = dirBidirectional
		l.PickingPriority = 10
	}
}

// canMove 判断从 from 沿增量 d 移动到 to 是否合法，校验两端方向约束。
func canMove(from, to planCell, d [2]int) bool {
	dir := moveDir(d)
	return allowedOut(from, dir) && allowedOut(to, dir)
}

// allowedOut 判断格点 c 是否允许沿方向 dir 离开，规则与 route 包一致。
func allowedOut(c planCell, dir string) bool {
	if c.typ == "RACK" {
		return c.dir == dir && (dir == dirNorthToSouth || dir == dirSouthToNorth)
	}
	if c.dir == "" || c.dir == dirBidirectional {
		return true
	}
	return c.dir == dir
}

// moveDir 根据位移增量返回对应的通行方向枚举。
func moveDir(d [2]int) string {
	switch {
	case d[1] == 1:
		return dirNorthToSouth
	case d[1] == -1:
		return dirSouthToNorth
	case d[0] == -1:
		return dirEastToWest
	case d[0] == 1:
		return dirWestToEast
	}
	return ""
}
