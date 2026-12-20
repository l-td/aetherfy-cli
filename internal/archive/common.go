package archive

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// AetherfyConfig represents the parsed aetherfy.yaml file.
//
// ITS YAML TAGS ARE THE CLI'S FIELD SET. A key in the file that no tag here
// names is refused before upload (CheckConfigKeys, which also refuses the keys
// the platform owns: CheckPlatformFields), and the set is compared
// with the control plane's AetherfyConfig model wherever that checkout exists
// (TestKnownFieldsEqualTheControlPlaneModel). So every field the server accepts
// has a field here, including the ones the CLI never reads.
type AetherfyConfig struct {
	Runtime    string   `yaml:"runtime"`
	Type       string   `yaml:"type"`
	Regions    []string `yaml:"regions"`
	MemoryMB   int      `yaml:"memory_mb"`
	KeepAlive  bool     `yaml:"keep_alive"`
	Entrypoint string   `yaml:"entrypoint,omitempty"`
	// Schedule is the `schedule:` BLOCK, valid on an agent of either type: its
	// 5-field UTC cron expression and an optional deadline. The server is the
	// authoritative validator (CP-2) — the CLI never validates cron client-side.
	// The string form it had before is refused (CheckScheduleForm). Like every
	// field here, a deploy applies the file whole: omitted (or null), the agent
	// has no schedule. It changes with any deploy, so it must NOT get a
	// runtime-style immutability special-case in the diff view.
	Schedule *ScheduleConfig `yaml:"schedule,omitempty"`

	// Declared so they are KNOWN, not because the CLI reads them. Typed `any`
	// on purpose: the server is the validator of their values, and a Go type
	// here would refuse a value it accepts (a quoted "5" for an int, say)
	// before the server ever saw it.
	IdleTimeoutMinutes any `yaml:"idle_timeout_minutes,omitempty"`
	// How long a replaced version of a service keeps running to let its open
	// calls end (a service's only: the server refuses it on a task).
	DrainTimeoutMinutes any `yaml:"drain_timeout_minutes,omitempty"`
	// How long a service's server has to start listening once launched (a service's only: the server
	// refuses it on a task).
	StartupTimeoutSeconds any `yaml:"startup_timeout_seconds,omitempty"`
	GithubDependencies    any `yaml:"github_dependencies,omitempty"`
	// The paths a runtime: dockerfile agent writes; the server validates them.
	WritablePaths any          `yaml:"writable_paths,omitempty"`
	Spawn         *SpawnConfig `yaml:"spawn,omitempty"`
	// Repository paths deployed with the agent besides its folder ("../../shared"). Typed `any` like the
	// fields above, but READ: `afy deploy` packs them, so it checks them first (Includes, include.go).
	Include any `yaml:"include,omitempty"`
}

// ScheduleConfig is the `schedule:` block. A struct, not `any`, because its field
// names are checked too: `schedule.deadlin_minutes` is refused like a top-level typo.
//
// Cron is a string (the server validates the expression, not the CLI).
// DeadlineMinutes is typed `any`, like the other optional numbers the CLI never
// reads (idle_timeout_minutes, drain_timeout_minutes): the server validates its
// value, and a Go int here would refuse a value it accepts (a quoted "60", say)
// before the server saw it.
type ScheduleConfig struct {
	Cron            string `yaml:"cron"`
	DeadlineMinutes any    `yaml:"deadline_minutes,omitempty"`
}

// SpawnConfig is the `spawn:` block. A struct, not `any`, because its field
// names are checked too: `spawn.workres` is refused like a top-level typo.
type SpawnConfig struct {
	Enabled any `yaml:"enabled,omitempty"`
	Workers any `yaml:"workers,omitempty"`
}

// MissingConfigMessage is the control plane's sentence for a release without
// aetherfy.yaml (shared/config_parser.py MISSING_CONFIG_MESSAGE): an upload
// and a push without one are refused with it. The CLI refuses a deploy before
// uploading, so the server's sentence cannot arrive; this one says the same
// thing, the same way, after the path it looked at, as the push refusal names
// the repo, commit, branch and path it read.
const MissingConfigMessage = "Missing required aetherfy.yaml. Add it beside your code with at least `runtime:`; " +
	"every field it leaves out takes its default."

// MissingConfigError is a folder without aetherfy.yaml.
type MissingConfigError struct{ Path string }

func (e *MissingConfigError) Error() string { return e.Path + ": " + MissingConfigMessage }

// ParseAetherfyConfig reads and parses aetherfy.yaml from the given directory
func ParseAetherfyConfig(dir string) (*AetherfyConfig, error) {
	configPath := filepath.Join(dir, "aetherfy.yaml")
	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, &MissingConfigError{Path: configPath}
		}
		return nil, fmt.Errorf("failed to read aetherfy.yaml: %w", err)
	}
	// BEFORE the decode: a `schedule:` written as a string would fail the typed
	// decode with a message about Go types, where the key checks say what to write
	// instead. They pass bytes that are not YAML through, so a file that is not
	// YAML at all still gets the decode's own error.
	if err := CheckConfigKeys(data); err != nil {
		return nil, err
	}
	var cfg AetherfyConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse aetherfy.yaml: %w", err)
	}
	return &cfg, nil
}

// DefaultIgnorePatterns are patterns to ignore by default
var DefaultIgnorePatterns = []string{
	".git",
	".gitignore",
	".env",
	".env.*",
	"__pycache__",
	"*.pyc",
	"*.pyo",
	".pytest_cache",
	".mypy_cache",
	"node_modules",
	".npm",
	"venv",
	".venv",
	"env",
	".DS_Store",
	"Thumbs.db",
	"*.log",
	".afyignore",
}

// shouldIgnore checks if a path should be ignored based on patterns
func shouldIgnore(path string, isDir bool, patterns []string) bool {
	// Normalize path separators
	path = filepath.ToSlash(path)
	base := filepath.Base(path)

	for _, pattern := range patterns {
		// Check exact match on base name
		if matched, _ := filepath.Match(pattern, base); matched {
			return true
		}

		// Check if pattern matches any part of the path
		parts := strings.Split(path, "/")
		for _, part := range parts {
			if matched, _ := filepath.Match(pattern, part); matched {
				return true
			}
		}
	}

	return false
}

// LoadIgnorePatterns reads patterns from .afyignore file
func LoadIgnorePatterns(dir string) ([]string, error) {
	ignoreFile := filepath.Join(dir, ".afyignore")

	data, err := os.ReadFile(ignoreFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // No ignore file is fine
		}
		return nil, err
	}

	var patterns []string
	lines := strings.Split(string(data), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		// Skip empty lines and comments
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		patterns = append(patterns, line)
	}

	return patterns, nil
}

// ValidateAetherfyConfig checks that aetherfy.yaml exists and contains the
// one field the backend requires: runtime. entrypoint is optional — the
// backend falls back to a runtime-specific default (main.py, index.js,
// main.ts) if not declared. The agent is not named in the file: a folder
// reaches its agent through .aetherfy/agent.json.
func ValidateAetherfyConfig(dir string) error {
	cfg, err := ParseAetherfyConfig(dir)
	if err != nil {
		return err
	}
	var missing []string
	if cfg.Runtime == "" {
		missing = append(missing, "runtime")
	}
	if len(missing) > 0 {
		return fmt.Errorf("aetherfy.yaml is missing required field(s): %s", strings.Join(missing, ", "))
	}
	if _, err := Includes(cfg.Include); err != nil {
		return err
	}
	return nil
}

// ParseAfyIgnore reads patterns from .afyignore file (alias for LoadIgnorePatterns)
func ParseAfyIgnore(dir string) ([]string, error) {
	return LoadIgnorePatterns(dir)
}

// ShouldIgnore checks if a path should be ignored (exported version)
func ShouldIgnore(path string, customPatterns []string) bool {
	allPatterns := append(DefaultIgnorePatterns, customPatterns...)
	return shouldIgnore(path, false, allPatterns)
}
