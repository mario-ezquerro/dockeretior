package compose

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// RawComposeFile is an intermediate struct for parsing Compose YAML.
type RawComposeFile struct {
	Version  string               `yaml:"version,omitempty"`
	Services map[string]yaml.Node `yaml:"services"`
	Networks yaml.Node            `yaml:"networks"`
	Volumes  yaml.Node            `yaml:"volumes"`
}

// resolveAlias unwraps YAML alias nodes (with cycle guard).
func resolveAlias(node *yaml.Node) *yaml.Node {
	for depth := 0; node != nil && node.Kind == yaml.AliasNode && depth < 16; depth++ {
		node = node.Alias
	}
	return node
}

// ParseComposeStack reads and parses a compose file into a structured ComposeStack.
func ParseComposeStack(path string) (*ComposeStack, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("error reading file %s: %w", path, err)
	}

	var raw RawComposeFile
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("error unmarshaling compose file: %w", err)
	}

	stack := &ComposeStack{
		FilePath: path,
		FileName: filepath.Base(path),
		Services: make(map[string]ServiceInfo),
		Networks: extractKeysOrList(&raw.Networks),
		Volumes:  extractKeysOrList(&raw.Volumes),
	}

	for svcName, node := range raw.Services {
		nodeCopy := node
		svc := parseServiceNode(svcName, &nodeCopy)
		stack.Services[svcName] = svc
	}

	return stack, nil
}

func parseServiceNode(name string, node *yaml.Node) ServiceInfo {
	svc := ServiceInfo{
		Name:        name,
		Environment: make(map[string]string),
	}

	node = resolveAlias(node)
	if node == nil || node.Kind != yaml.MappingNode {
		return svc
	}

	hasBuild := false
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i].Value
		valNode := resolveAlias(node.Content[i+1])
		if valNode == nil {
			continue
		}

		switch key {
		case "image":
			svc.Image = valNode.Value
		case "build":
			hasBuild = true
		case "container_name":
			svc.ContainerName = valNode.Value
		case "command":
			if valNode.Kind == yaml.ScalarNode {
				svc.Command = valNode.Value
			} else if valNode.Kind == yaml.SequenceNode {
				var parts []string
				for _, p := range valNode.Content {
					p = resolveAlias(p)
					if p != nil {
						parts = append(parts, p.Value)
					}
				}
				svc.Command = strings.Join(parts, " ")
			}
		case "restart":
			svc.Restart = valNode.Value
		case "ports":
			svc.Ports = extractStringSequenceOrObjects(valNode)
		case "volumes":
			svc.Volumes = extractStringSequenceOrObjects(valNode)
		case "networks":
			svc.Networks = extractKeysOrList(valNode)
		case "depends_on":
			svc.DependsOn = parseDependsOn(valNode)
		case "environment":
			svc.Environment = parseEnvironment(valNode)
		case "healthcheck":
			svc.Healthcheck = parseHealthcheck(valNode)
		}
	}

	if svc.Image == "" && hasBuild {
		svc.Image = "(build)"
	}

	return svc
}

func parseDependsOn(node *yaml.Node) []string {
	node = resolveAlias(node)
	if node == nil {
		return nil
	}
	var deps []string
	if node.Kind == yaml.SequenceNode {
		for _, item := range node.Content {
			item = resolveAlias(item)
			if item != nil && item.Kind == yaml.ScalarNode {
				deps = append(deps, item.Value)
			}
		}
	} else if node.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(node.Content); i += 2 {
			depName := node.Content[i].Value
			deps = append(deps, depName)
		}
	}
	sort.Strings(deps)
	return deps
}

func parseEnvironment(node *yaml.Node) map[string]string {
	env := make(map[string]string)
	node = resolveAlias(node)
	if node == nil {
		return env
	}
	if node.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(node.Content); i += 2 {
			k := node.Content[i].Value
			vNode := resolveAlias(node.Content[i+1])
			if vNode != nil {
				env[k] = vNode.Value
			}
		}
	} else if node.Kind == yaml.SequenceNode {
		for _, item := range node.Content {
			item = resolveAlias(item)
			if item == nil {
				continue
			}
			val := item.Value
			parts := strings.SplitN(val, "=", 2)
			if len(parts) == 2 {
				env[parts[0]] = parts[1]
			} else if len(parts) == 1 {
				env[parts[0]] = ""
			}
		}
	}
	return env
}

func parseHealthcheck(node *yaml.Node) *HealthcheckInfo {
	node = resolveAlias(node)
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	hc := &HealthcheckInfo{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i].Value
		val := resolveAlias(node.Content[i+1])
		if val == nil {
			continue
		}
		switch key {
		case "test":
			if val.Kind == yaml.ScalarNode {
				hc.Test = val.Value
			} else if val.Kind == yaml.SequenceNode {
				var parts []string
				for _, p := range val.Content {
					p = resolveAlias(p)
					if p != nil {
						parts = append(parts, p.Value)
					}
				}
				hc.Test = strings.Join(parts, " ")
			}
		case "interval":
			hc.Interval = val.Value
		case "timeout":
			hc.Timeout = val.Value
		case "start_period":
			hc.StartPeriod = val.Value
		case "retries":
			var r int
			if _, err := fmt.Sscanf(val.Value, "%d", &r); err == nil && r > 0 {
				hc.Retries = r
			}
		}
	}
	return hc
}

func extractStringSequenceOrObjects(node *yaml.Node) []string {
	node = resolveAlias(node)
	if node == nil {
		return nil
	}
	var results []string
	if node.Kind == yaml.SequenceNode {
		for _, item := range node.Content {
			item = resolveAlias(item)
			if item == nil {
				continue
			}
			if item.Kind == yaml.ScalarNode {
				results = append(results, item.Value)
			} else if item.Kind == yaml.MappingNode {
				// E.g. long syntax for ports or volumes
				var target, published string
				for i := 0; i+1 < len(item.Content); i += 2 {
					k := item.Content[i].Value
					vNode := resolveAlias(item.Content[i+1])
					if vNode == nil {
						continue
					}
					v := vNode.Value
					if k == "target" || k == "container" {
						target = v
					} else if k == "published" || k == "host" || k == "source" {
						published = v
					}
				}
				if published != "" && target != "" {
					results = append(results, fmt.Sprintf("%s:%s", published, target))
				} else if target != "" {
					results = append(results, target)
				}
			}
		}
	}
	return results
}

func extractKeysOrList(node *yaml.Node) []string {
	node = resolveAlias(node)
	if node == nil {
		return nil
	}
	var list []string
	if node.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(node.Content); i += 2 {
			list = append(list, node.Content[i].Value)
		}
	} else if node.Kind == yaml.SequenceNode {
		for _, item := range node.Content {
			item = resolveAlias(item)
			if item != nil && item.Kind == yaml.ScalarNode {
				list = append(list, item.Value)
			}
		}
	}
	return list
}
