package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func claudeRoot() string {
	return filepath.Join(os.Getenv("HOME"), ".claude", "projects")
}

func codexRoot() string {
	return filepath.Join(os.Getenv("HOME"), ".codex", "sessions")
}

func geminiRoot() string {
	home, _ := os.UserHomeDir()
	if dir := os.Getenv("GEMINI_CLI_HOME"); dir != "" {
		home = expandHome(dir)
	}
	if os.Getenv("SANDBOX") == "sandbox-exec" {
		return filepath.Join(home, ".cache", ".gemini", "tmp")
	}
	return filepath.Join(home, ".gemini", "tmp")
}

// piRoot resolves Pi's session directory the way Pi itself does
// (packages/coding-agent/src/config.ts): PI_CODING_AGENT_SESSION_DIR wins,
// then PI_CODING_AGENT_DIR/sessions, then ~/.pi/agent/sessions.
func piRoot() string {
	if dir := os.Getenv("PI_CODING_AGENT_SESSION_DIR"); dir != "" {
		return expandHome(dir)
	}
	if dir := os.Getenv("PI_CODING_AGENT_DIR"); dir != "" {
		return filepath.Join(expandHome(dir), "sessions")
	}
	return filepath.Join(os.Getenv("HOME"), ".pi", "agent", "sessions")
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		return filepath.Join(os.Getenv("HOME"), p[1:])
	}
	return p
}

func toolRoot(tool string) (string, error) {
	switch tool {
	case "claude":
		return claudeRoot(), nil
	case "codex":
		return codexRoot(), nil
	case "pi":
		return piRoot(), nil
	case "gemini":
		return geminiRoot(), nil
	default:
		return "", fmt.Errorf("unknown tool: %s", tool)
	}
}

func walkGeminiTraceSessions(root string, visit func(string, os.FileInfo)) error {
	projects, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, project := range projects {
		if !project.IsDir() {
			continue
		}
		chats := filepath.Join(root, project.Name(), "chats")
		entries, _ := os.ReadDir(chats)
		sessions := make(map[string]os.FileInfo)
		for _, entry := range entries {
			name := entry.Name()
			ext := filepath.Ext(name)
			if !entry.Type().IsRegular() || !strings.HasPrefix(name, "session-") || (ext != ".json" && ext != ".jsonl") {
				continue
			}
			if info, err := entry.Info(); err == nil && info.Size() != 0 {
				sessions[name] = info
			}
		}
		for _, entry := range entries {
			name := entry.Name()
			// A resumed legacy session leaves its original .json beside the .jsonl.
			if info := sessions[name]; info != nil && (filepath.Ext(name) != ".json" || sessions[name+"l"] == nil) {
				visit(filepath.Join(chats, name), info)
			}
		}
	}
	return nil
}

// scanTool returns the tool's session files modified at or after `since`.
func scanTool(tool string, since time.Time) ([]string, error) {
	root, err := toolRoot(tool)
	if err != nil {
		return nil, err
	}
	switch tool {
	case "codex":
		return scanCodex(root, since)
	case "gemini":
		return scanGemini(root, since)
	}
	return walkSessions(root, since)
}

// scanGemini returns Gemini CLI's main session files modified at or after
// `since`, skipping subagent, checkpoint and log files.
func scanGemini(root string, since time.Time) ([]string, error) {
	var out []string
	err := walkGeminiTraceSessions(root, func(path string, info os.FileInfo) {
		if !info.ModTime().Before(since) {
			out = append(out, path)
		}
	})
	return out, err
}

// walkSessions returns every .jsonl file under root modified at or after
// `since`. Claude Code nests sessions one directory per project and Pi one
// directory per working directory; both trees are walked whole.
func walkSessions(root string, since time.Time) ([]string, error) {
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return nil, nil
	}
	var out []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if info.ModTime().Before(since) {
			return nil
		}
		out = append(out, path)
		return nil
	})
	return out, err
}

// scanCodex walks the date-partitioned tree for `since`..now and returns files
// modified at or after `since`. Faster than walking the entire tree.
func scanCodex(root string, since time.Time) ([]string, error) {
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return nil, nil
	}
	var out []string
	day := time.Date(since.Year(), since.Month(), since.Day(), 0, 0, 0, 0, since.Location())
	end := time.Now().AddDate(0, 0, 1)
	for d := day; d.Before(end); d = d.AddDate(0, 0, 1) {
		dir := filepath.Join(root, fmt.Sprintf("%04d/%02d/%02d", d.Year(), d.Month(), d.Day()))
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			if info.ModTime().Before(since) {
				continue
			}
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out, nil
}
