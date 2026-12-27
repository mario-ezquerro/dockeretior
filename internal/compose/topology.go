package compose

import (
	"fmt"
	"sort"
	"strings"

	"github.com/mattn/go-runewidth"
)

// BuildTopologyGraph analyzes dependencies and constructs layered tiers.
func BuildTopologyGraph(stack *ComposeStack) *TopologyGraph {
	if stack == nil || len(stack.Services) == 0 {
		return &TopologyGraph{}
	}

	graph := &TopologyGraph{
		AllDependencies: make(map[string][]string),
		Dependents:      make(map[string][]string),
	}

	inDegree := make(map[string]int)  // how many known services depend on this service
	outDegree := make(map[string]int) // how many services this service depends on

	for name, svc := range stack.Services {
		depsCopy := make([]string, len(svc.DependsOn))
		copy(depsCopy, svc.DependsOn)
		sort.Strings(depsCopy)
		graph.AllDependencies[name] = depsCopy
		outDegree[name] = len(depsCopy)
		if _, ok := inDegree[name]; !ok {
			inDegree[name] = 0
		}
		for _, dep := range depsCopy {
			if _, exists := stack.Services[dep]; !exists {
				continue
			}
			graph.Dependents[dep] = append(graph.Dependents[dep], name)
			inDegree[dep]++
		}
	}

	for dep := range graph.Dependents {
		sort.Strings(graph.Dependents[dep])
	}

	// Classify into tiers
	var rootSvcs, middleSvcs, leafSvcs []string

	for name, svc := range stack.Services {
		isDB := isDatabaseOrStore(name, svc.Image)

		if outDegree[name] == 0 && (inDegree[name] > 0 || isDB) {
			leafSvcs = append(leafSvcs, name)
		} else if inDegree[name] == 0 {
			rootSvcs = append(rootSvcs, name)
		} else {
			middleSvcs = append(middleSvcs, name)
		}
	}

	sort.Strings(rootSvcs)
	sort.Strings(middleSvcs)
	sort.Strings(leafSvcs)

	graph.RootServices = rootSvcs
	graph.MiddleServices = middleSvcs
	graph.LeafServices = leafSvcs

	var tiers []DependencyTier

	if len(rootSvcs) > 0 {
		var tierSvcs []ServiceInfo
		for _, n := range rootSvcs {
			tierSvcs = append(tierSvcs, stack.Services[n])
		}
		tiers = append(tiers, DependencyTier{
			Level:    1,
			Label:    "Ingress / Frontend / Entrypoint",
			Services: tierSvcs,
		})
	}

	if len(middleSvcs) > 0 {
		var tierSvcs []ServiceInfo
		for _, n := range middleSvcs {
			tierSvcs = append(tierSvcs, stack.Services[n])
		}
		tiers = append(tiers, DependencyTier{
			Level:    2,
			Label:    "Lógica de Negocio / APIs / Workers",
			Services: tierSvcs,
		})
	}

	if len(leafSvcs) > 0 {
		var tierSvcs []ServiceInfo
		for _, n := range leafSvcs {
			tierSvcs = append(tierSvcs, stack.Services[n])
		}
		tiers = append(tiers, DependencyTier{
			Level:    3,
			Label:    "Bases de Datos / Caché / Almacenamiento",
			Services: tierSvcs,
		})
	}

	graph.Tiers = tiers
	return graph
}

func pluralize(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

// RenderTopologyASCII generates an ASCII visual map of the compose services and connections.
func RenderTopologyASCII(stack *ComposeStack, graph *TopologyGraph, maxWidth int) string {
	if stack == nil || len(stack.Services) == 0 {
		return "  (No hay servicios definidos en este archivo Compose)\n"
	}

	var sb strings.Builder

	// 1. Render summary header with proper singular/plural
	sb.WriteString(fmt.Sprintf(" 📦 STACK: %s (%s, %s, %s)\n\n",
		stack.FileName,
		pluralize(len(stack.Services), "servicio", "servicios"),
		pluralize(len(stack.Networks), "red", "redes"),
		pluralize(len(stack.Volumes), "volumen", "volúmenes"),
	))

	// 2. Render each tier with connection arrows
	for tierIdx, tier := range graph.Tiers {
		sb.WriteString(fmt.Sprintf(" ── Nivel %d: %s ──\n", tier.Level, tier.Label))

		var boxes [][]string
		for _, svc := range tier.Services {
			box := formatServiceBox(svc, 32)
			boxes = append(boxes, box)
		}

		combinedBoxes := renderSideBySideBoxes(boxes, maxWidth-4)
		for _, line := range combinedBoxes {
			sb.WriteString("  " + line + "\n")
		}

		if tierIdx < len(graph.Tiers)-1 {
			sb.WriteString("            │\n")
			sb.WriteString("            ▼ (depends_on)\n")
		}
	}

	// 3. Render deterministic textual dependency matrix
	sb.WriteString("\n ── Mapa de Dependencias y Enlaces ────────────────────────\n")
	svcNames := make([]string, 0, len(stack.Services))
	for name := range stack.Services {
		svcNames = append(svcNames, name)
	}
	sort.Strings(svcNames)

	hasDeps := false
	for _, svcName := range svcNames {
		svc := stack.Services[svcName]
		if len(svc.DependsOn) > 0 {
			hasDeps = true
			deps := make([]string, len(svc.DependsOn))
			copy(deps, svc.DependsOn)
			sort.Strings(deps)
			sb.WriteString(fmt.Sprintf("  • %-16s ──depends_on──▶ [%s]\n",
				svcName, strings.Join(deps, ", ")))
		}
	}
	if !hasDeps {
		sb.WriteString("  (Los servicios no tienen directivas 'depends_on' explícitas; operan de forma independiente)\n")
	}

	return sb.String()
}

func truncateCellWidth(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if runewidth.StringWidth(s) <= maxW {
		return s
	}
	if maxW <= 3 {
		var sb strings.Builder
		cur := 0
		for _, r := range s {
			rw := runewidth.RuneWidth(r)
			if cur+rw > maxW {
				break
			}
			sb.WriteRune(r)
			cur += rw
		}
		return sb.String()
	}

	var sb strings.Builder
	cur := 0
	for _, r := range s {
		rw := runewidth.RuneWidth(r)
		if cur+rw > maxW-3 {
			break
		}
		sb.WriteRune(r)
		cur += rw
	}
	sb.WriteString("...")
	return sb.String()
}

func padCellWidth(s string, targetW int) string {
	w := runewidth.StringWidth(s)
	if w >= targetW {
		return s
	}
	return s + strings.Repeat(" ", targetW-w)
}

func formatServiceBox(svc ServiceInfo, boxWidth int) []string {
	if boxWidth < 28 {
		boxWidth = 28
	}

	icon := "📦"
	if isDatabaseOrStore(svc.Name, svc.Image) {
		icon = "🗄"
	} else if strings.Contains(strings.ToLower(svc.Name), "api") || strings.Contains(strings.ToLower(svc.Name), "app") {
		icon = "🚀"
	} else if strings.Contains(strings.ToLower(svc.Name), "web") || strings.Contains(strings.ToLower(svc.Name), "proxy") || strings.Contains(strings.ToLower(svc.Name), "traefik") || strings.Contains(strings.ToLower(svc.Name), "nginx") {
		icon = "🌐"
	}

	innerW := boxWidth - 4
	topBorder := "┌" + strings.Repeat("─", boxWidth-2) + "┐"
	botBorder := "└" + strings.Repeat("─", boxWidth-2) + "┘"

	title := fmt.Sprintf("%s %s", icon, svc.Name)
	line1 := fmt.Sprintf("│ %s │", padCellWidth(truncateCellWidth(title, innerW), innerW))

	imgStr := "img: " + svc.Image
	line2 := fmt.Sprintf("│ %s │", padCellWidth(truncateCellWidth(imgStr, innerW), innerW))

	extraStr := ""
	if len(svc.Ports) > 0 {
		extraStr = "ports: " + strings.Join(svc.Ports, ",")
	} else if len(svc.Volumes) > 0 {
		extraStr = fmt.Sprintf("vols: %d montados", len(svc.Volumes))
	} else if len(svc.Networks) > 0 {
		extraStr = "net: " + strings.Join(svc.Networks, ",")
	}
	line3 := fmt.Sprintf("│ %s │", padCellWidth(truncateCellWidth(extraStr, innerW), innerW))

	return []string{topBorder, line1, line2, line3, botBorder}
}

func renderSideBySideBoxes(boxes [][]string, maxW int) []string {
	if len(boxes) == 0 {
		return nil
	}

	boxW := 32
	boxesPerRow := maxW / (boxW + 2)
	if boxesPerRow < 1 {
		boxesPerRow = 1
	}

	var finalLines []string

	for i := 0; i < len(boxes); i += boxesPerRow {
		end := i + boxesPerRow
		if end > len(boxes) {
			end = len(boxes)
		}

		chunk := boxes[i:end]
		boxHeight := len(chunk[0])

		for row := 0; row < boxHeight; row++ {
			var rowParts []string
			for _, b := range chunk {
				if row < len(b) {
					rowParts = append(rowParts, b[row])
				}
			}
			finalLines = append(finalLines, strings.Join(rowParts, "  "))
		}
		if end < len(boxes) {
			finalLines = append(finalLines, "")
		}
	}

	return finalLines
}

func isDatabaseOrStore(name, image string) bool {
	combined := strings.ToLower(name + " " + image)
	dbKeywords := []string{
		"postgres", "mysql", "mariadb", "redis", "mongo",
		"cockroach", "elasticsearch", "influxdb", "clickhouse",
		"memcached", "rabbitmq", "kafka", "scylla", "cassand",
	}
	for _, kw := range dbKeywords {
		if strings.Contains(combined, kw) {
			return true
		}
	}
	return false
}
