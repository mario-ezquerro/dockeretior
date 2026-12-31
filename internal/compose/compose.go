package compose

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ComposeProject represents a detected Docker Compose project.
type ComposeProject struct {
	FilePath string             `json:"file_path"`
	FileName string             `json:"file_name"`
	Services map[string]Service `json:"services"`
	Stack    *ComposeStack      `json:"stack,omitempty"`
	Graph    *TopologyGraph     `json:"graph,omitempty"`
}

// Service represents a parsed service definition inside compose.
type Service struct {
	Image         string   `yaml:"image"`
	ContainerName string   `yaml:"container_name"`
	Ports         []string `yaml:"ports"`
	Restart       string   `yaml:"restart"`
}

type lightweightCompose struct {
	Services map[string]any `yaml:"services"`
}

// FileEntry represents an item in the directory explorer.
type FileEntry struct {
	Name         string
	Path         string
	IsDir        bool
	IsCompose    bool
	ServiceCount int
}

// GetProcessCwd discovers the live current working directory of a child process (macOS / Linux).
func GetProcessCwd(pid int) string {
	if pid > 0 {
		if runtime.GOOS == "linux" {
			if target, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid)); err == nil {
				return target
			}
		}
		if runtime.GOOS == "darwin" {
			out, err := exec.Command("lsof", "-a", "-p", fmt.Sprintf("%d", pid), "-d", "cwd", "-Fn").Output()
			if err == nil {
				for _, line := range strings.Split(string(out), "\n") {
					if strings.HasPrefix(line, "n") && len(line) > 1 {
						return strings.TrimSpace(line[1:])
					}
				}
			}
		}
	}
	cwd, _ := os.Getwd()
	return cwd
}

func inspectComposeYAML(path string) (isCompose bool, serviceCount int) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, 0
	}
	var lw lightweightCompose
	if err := yaml.Unmarshal(data, &lw); err != nil {
		return false, 0
	}
	if len(lw.Services) == 0 {
		return false, 0
	}
	return true, len(lw.Services)
}

// ScanDirectory lists files, subfolders and any YAML compose files in the target directory.
func ScanDirectory(dir string) ([]FileEntry, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	var results []FileEntry

	// Add parent directory option
	parentDir := filepath.Dir(dir)
	if parentDir != dir {
		results = append(results, FileEntry{
			Name:  "..",
			Path:  parentDir,
			IsDir: true,
		})
	}

	// 1. First add subdirectories
	for _, entry := range entries {
		if entry.IsDir() {
			if strings.HasPrefix(entry.Name(), ".") {
				continue // Skip hidden directories like .git
			}
			results = append(results, FileEntry{
				Name:  entry.Name() + "/",
				Path:  filepath.Join(dir, entry.Name()),
				IsDir: true,
			})
		}
	}

	// 2. Add YAML and Compose files using lightweight inspection
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if ext == ".yml" || ext == ".yaml" {
			fullPath := filepath.Join(dir, name)
			isComp, svcCount := inspectComposeYAML(fullPath)
			results = append(results, FileEntry{
				Name:         name,
				Path:         fullPath,
				IsDir:        false,
				IsCompose:    isComp,
				ServiceCount: svcCount,
			})
		}
	}

	return results, nil
}

// ParseComposeFile reads and parses a compose file in a single pass.
func ParseComposeFile(path string) (*ComposeProject, error) {
	stack, err := ParseComposeStack(path)
	if err != nil {
		return nil, err
	}

	services := make(map[string]Service, len(stack.Services))
	for name, info := range stack.Services {
		services[name] = Service{
			Image:         info.Image,
			ContainerName: info.ContainerName,
			Ports:         info.Ports,
			Restart:       info.Restart,
		}
	}

	return &ComposeProject{
		FilePath: path,
		FileName: filepath.Base(path),
		Services: services,
		Stack:    stack,
		Graph:    BuildTopologyGraph(stack),
	}, nil
}

// ExecuteCommand runs a docker compose subcommand against a specific compose file.
func ExecuteCommand(ctx context.Context, composeFile string, args ...string) (string, error) {
	commandCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	cmdArgs := []string{"compose", "-f", composeFile}
	cmdArgs = append(cmdArgs, args...)

	cmd := exec.CommandContext(commandCtx, "docker", cmdArgs...)
	// Run command inside the compose file directory
	cmd.Dir = filepath.Dir(composeFile)

	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("compose command failed (%v): %s", err, string(out))
	}
	return strings.TrimSpace(string(out)), nil
}
