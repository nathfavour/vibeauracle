package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nathfavour/vibeauracle/mcp"
	"github.com/spf13/cobra"
)

var (
	kyWorkspaceName string
	kyWorkspaceDesc string
	kyWorkspaceID   string
	kyPersonal      bool
	kyContent       string
	kyTags          string
	kyDescription   string
	kyPriority      string
	kyNext          string
	kyKind          string
	kyTitle         string
	kySessionID     string
	kyRepo          string
	kyGoalWorkspace string
	kyGoalFilter    string
	kyNoMirror      bool
)

type kylrixState struct {
	WorkspaceID string `json:"workspaceId,omitempty"`
	SessionID   string `json:"sessionId,omitempty"`
	Repo        string `json:"repo,omitempty"`
}

var kylrixCmd = &cobra.Command{
	Use:   "kylrix",
	Short: "Sync sessions, decisions and tasks with Kylrix",
	Long: `First-class Kylrix integration over its MCP server. Use checkpoints for
agentic session continuity, ideas for decisions/context, and goals for
tasks and todos inside the project workspace.`,
}

func kylrixStatePath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "kylrix-state.json"
	}
	return filepath.Join(home, ".vibeauracle", "kylrix.json")
}

func loadKylrixState() kylrixState {
	var st kylrixState
	raw, err := os.ReadFile(kylrixStatePath())
	if err == nil {
		_ = json.Unmarshal(raw, &st)
	}
	if st.Repo == "" {
		st.Repo = detectRepoSlug()
	}
	return st
}

func saveKylrixState(st kylrixState) {
	path := kylrixStatePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	b, _ := json.MarshalIndent(st, "", "  ")
	_ = os.WriteFile(path, b, 0o600)
}

func detectRepoSlug() string {
	out, err := exec.Command("git", "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	u := strings.TrimSpace(string(out))
	u = strings.TrimSuffix(u, ".git")
	if i := strings.Index(u, "github.com:"); i >= 0 {
		return u[i+len("github.com:"):]
	}
	if i := strings.Index(u, "github.com/"); i >= 0 {
		return u[i+len("github.com/"):]
	}
	parts := strings.Split(strings.TrimRight(u, "/"), "/")
	if len(parts) >= 2 {
		return parts[len(parts)-2] + "/" + parts[len(parts)-1]
	}
	return u
}

func withKylrix(ctx context.Context, fn func(*mcp.Manager) error) error {
	mgr, err := mcp.LoadManager()
	if err != nil {
		return err
	}
	defer mgr.Close()
	if _, ok := mgr.ServerConfig("kylrix"); !ok {
		return fmt.Errorf("kylrix MCP server is not configured")
	}
	if mcp.KylrixToken() == "" {
		return fmt.Errorf("no Kylrix credentials found; set KYLRIX_TOKEN or log in with the kylrix CLI")
	}
	return fn(mgr)
}

func kyCall(ctx context.Context, mgr *mcp.Manager, tool string, args any) (string, error) {
	var raw json.RawMessage
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return "", err
		}
		raw = b
	}
	res, err := mgr.CallRef(ctx, tool, raw)
	if err != nil {
		return "", err
	}
	text := res.Text()
	if res.IsError {
		return text, fmt.Errorf("kylrix %s failed: %s", tool, strings.TrimSpace(text))
	}
	return text, nil
}

var idFieldRe = regexp.MustCompile(`"(?:id|workspaceId|ideaId|goalId|sessionId)"\s*:\s*"([^"]+)"`)

func extractID(text string) string {
	var v any
	if json.Unmarshal([]byte(text), &v) == nil {
		if id := findID(v); id != "" {
			return id
		}
	}
	m := idFieldRe.FindStringSubmatch(text)
	if len(m) == 2 {
		return m[1]
	}
	return ""
}

func findID(v any) string {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range []string{"id", "workspaceId", "ideaId", "goalId", "sessionId"} {
			switch val := x[k].(type) {
			case string:
				if val != "" {
					return val
				}
			case map[string]any:
				if id := findID(val); id != "" {
					return id
				}
			}
		}
		for _, val := range x {
			if id := findID(val); id != "" {
				return id
			}
		}
	case []any:
		if len(x) > 0 {
			return findID(x[0])
		}
	}
	return ""
}

func ensureKylrixWorkspace(ctx context.Context, mgr *mcp.Manager, st *kylrixState) (string, error) {
	name := kyWorkspaceName
	if name == "" {
		name = "vibeauracle"
	}
	if kyWorkspaceID != "" {
		st.WorkspaceID = kyWorkspaceID
		saveKylrixState(*st)
		return kyWorkspaceID, nil
	}
	if st.WorkspaceID != "" {
		return st.WorkspaceID, nil
	}
	listText, err := kyCall(ctx, mgr, "mcp__kylrix__list_workspaces", map[string]any{})
	if err != nil {
		return "", err
	}
	var workspaces []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	_ = json.Unmarshal([]byte(listText), &workspaces)
	for _, w := range workspaces {
		if strings.EqualFold(w.Name, name) {
			st.WorkspaceID = w.ID
			saveKylrixState(*st)
			return w.ID, nil
		}
	}
	desc := kyWorkspaceDesc
	if desc == "" {
		desc = "VibeAuracle — agentic engineering harness workspace"
	}
	created, err := kyCall(ctx, mgr, "mcp__kylrix__create_workspace", map[string]any{
		"name":        name,
		"description": desc,
	})
	if err != nil {
		return "", err
	}
	id := extractID(created)
	if id == "" {
		return "", fmt.Errorf("could not extract workspace id from response: %s", strings.TrimSpace(created))
	}
	st.WorkspaceID = id
	saveKylrixState(*st)
	return id, nil
}

func ensureKylrixSession(ctx context.Context, mgr *mcp.Manager, st *kylrixState, workspaceID string) (string, error) {
	if kySessionID != "" {
		st.SessionID = kySessionID
		saveKylrixState(*st)
		return kySessionID, nil
	}
	if st.SessionID != "" {
		return st.SessionID, nil
	}
	listText, err := kyCall(ctx, mgr, "mcp__kylrix__list_agent_sessions", map[string]any{
		"scope":       "workspace",
		"workspaceId": workspaceID,
		"harness":     "vibeaura",
		"limit":       1,
	})
	if err == nil {
		var sessions []map[string]any
		if json.Unmarshal([]byte(listText), &sessions) == nil && len(sessions) > 0 {
			if id, _ := sessions[0]["id"].(string); id != "" {
				st.SessionID = id
				saveKylrixState(*st)
				return id, nil
			}
		}
	}
	title := kyTitle
	if title == "" {
		title = "vibeauracle harness session"
	}
	created, err := kyCall(ctx, mgr, "mcp__kylrix__create_agent_session", map[string]any{
		"title":       title,
		"harness":     "vibeaura",
		"workspaceId": workspaceID,
	})
	if err != nil {
		return "", err
	}
	id := extractID(created)
	if id == "" {
		return "", fmt.Errorf("could not extract session id from response: %s", strings.TrimSpace(created))
	}
	st.SessionID = id
	saveKylrixState(*st)
	return id, nil
}

func splitTags(s string) []string {
	var out []string
	for _, t := range strings.Split(s, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func gitBranchAndCommit() (string, string) {
	branch, _ := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD").Output()
	commit, _ := exec.Command("git", "rev-parse", "--short", "HEAD").Output()
	return strings.TrimSpace(string(branch)), strings.TrimSpace(string(commit))
}

var kylrixStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show Kylrix identity and workspace link",
	RunE: func(cmd *cobra.Command, args []string) error {
		return withKylrix(cmd.Context(), func(mgr *mcp.Manager) error {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			who, err := kyCall(ctx, mgr, "mcp__kylrix__whoami", map[string]any{})
			if err != nil {
				return err
			}
			st := loadKylrixState()
			fmt.Println(who)
			fmt.Printf("\nworkspace: %s\nsession:   %s\nrepo:      %s\n", st.WorkspaceID, st.SessionID, st.Repo)
			return nil
		})
	},
}

var kylrixWorkspaceCmd = &cobra.Command{
	Use:   "workspace",
	Short: "Ensure the project workspace exists and print its id",
	RunE: func(cmd *cobra.Command, args []string) error {
		return withKylrix(cmd.Context(), func(mgr *mcp.Manager) error {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			st := loadKylrixState()
			id, err := ensureKylrixWorkspace(ctx, mgr, &st)
			if err != nil {
				return err
			}
			fmt.Println(id)
			return nil
		})
	},
}

var kylrixIdeaCmd = &cobra.Command{
	Use:   "idea <title>",
	Short: "Store a decision or note in the workspace",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return withKylrix(cmd.Context(), func(mgr *mcp.Manager) error {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			st := loadKylrixState()
			payload := map[string]any{
				"title": args[0],
				"tags":  splitTags(kyTags),
			}
			if kyContent != "" {
				payload["content"] = kyContent
			}
			if !kyPersonal {
				id, err := ensureKylrixWorkspace(ctx, mgr, &st)
				if err != nil {
					return err
				}
				payload["workspaceId"] = id
			}
			out, err := kyCall(ctx, mgr, "mcp__kylrix__create_idea", payload)
			if err != nil {
				return err
			}
			fmt.Println(out)
			return nil
		})
	},
}

var kylrixGoalCmd = &cobra.Command{
	Use:     "goal <title>",
	Aliases: []string{"todo"},
	Short:   "Create a task/todo goal in the workspace",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return withKylrix(cmd.Context(), func(mgr *mcp.Manager) error {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			st := loadKylrixState()
			payload := map[string]any{
				"title": args[0],
				"tags":  splitTags(kyTags),
			}
			if kyDescription != "" {
				payload["description"] = kyDescription
			}
			if kyPriority != "" {
				payload["priority"] = kyPriority
			}
			if !kyPersonal {
				id, err := ensureKylrixWorkspace(ctx, mgr, &st)
				if err != nil {
					return err
				}
				payload["workspaceId"] = id
			}
			out, err := kyCall(ctx, mgr, "mcp__kylrix__create_goal", payload)
			if err != nil {
				return err
			}
			fmt.Println(out)
			return nil
		})
	},
}

var kylrixGoalsCmd = &cobra.Command{
	Use:   "goals",
	Short: "List workspace goals/todos",
	RunE: func(cmd *cobra.Command, args []string) error {
		return withKylrix(cmd.Context(), func(mgr *mcp.Manager) error {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			st := loadKylrixState()
			ws := kyGoalWorkspace
			if ws == "" {
				ws = st.WorkspaceID
			}
			if ws == "" {
				var err error
				ws, err = ensureKylrixWorkspace(ctx, mgr, &st)
				if err != nil {
					return err
				}
			}
			payload := map[string]any{"workspaceId": ws, "limit": 100}
			if kyGoalFilter != "" {
				payload["status"] = kyGoalFilter
			}
			out, err := kyCall(ctx, mgr, "mcp__kylrix__list_goals", payload)
			if err != nil {
				return err
			}
			var goals []struct {
				ID       string `json:"id"`
				Title    string `json:"title"`
				Status   string `json:"status"`
				Priority string `json:"priority"`
			}
			if json.Unmarshal([]byte(out), &goals) == nil && len(goals) > 0 {
				for _, g := range goals {
					fmt.Printf("%-38s %-12s %-7s %s\n", g.ID, g.Status, g.Priority, g.Title)
				}
				return nil
			}
			fmt.Println(out)
			return nil
		})
	},
}

var kylrixGoalStatusCmd = &cobra.Command{
	Use:   "goal-status <id> <status>",
	Short: "Update a goal status (todo|in_progress|done|blocked)",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		status := strings.ToLower(strings.TrimSpace(args[1]))
		switch status {
		case "todo", "in_progress", "done", "blocked":
		default:
			return fmt.Errorf("invalid status %q (want todo|in_progress|done|blocked)", args[1])
		}
		return withKylrix(cmd.Context(), func(mgr *mcp.Manager) error {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			out, err := kyCall(ctx, mgr, "mcp__kylrix__update_goal", map[string]any{
				"id":     args[0],
				"status": status,
			})
			if err != nil {
				return err
			}
			fmt.Println(out)
			return nil
		})
	},
}

var kylrixCheckpointCmd = &cobra.Command{
	Use:   "checkpoint <summary>",
	Short: "Append an agentic session checkpoint",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return withKylrix(cmd.Context(), func(mgr *mcp.Manager) error {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			st := loadKylrixState()
			ws, err := ensureKylrixWorkspace(ctx, mgr, &st)
			if err != nil {
				return err
			}
			sid, err := ensureKylrixSession(ctx, mgr, &st, ws)
			if err != nil {
				return err
			}
			payload := map[string]any{
				"sessionId": sid,
				"summary":   args[0],
				"kind":      kyKind,
				"title":     kyTitle,
				"next":      kyNext,
			}
			if payload["title"] == "" {
				delete(payload, "title")
			}
			if kyRepo != "" {
				payload["repo"] = kyRepo
			} else if st.Repo != "" {
				payload["repo"] = st.Repo
			}
			branch, commit := gitBranchAndCommit()
			if branch != "" {
				payload["branch"] = branch
			}
			if commit != "" {
				payload["commit"] = commit
			}
			out, err := kyCall(ctx, mgr, "mcp__kylrix__checkpoint_agent_session", payload)
			if err != nil {
				return err
			}
			fmt.Println(out)

			// Deployed Kylrix may not scope agent sessions to workspaces yet, so
			// mirror the checkpoint as a workspace idea for workspace visibility.
			if !kyNoMirror && ws != "" {
				headline := kyTitle
				if headline == "" {
					headline = args[0]
					if len(headline) > 72 {
						headline = headline[:72] + "..."
					}
				}
				body := fmt.Sprintf("%s\n\nSession: %s\nKind: %s", args[0], sid, kyKind)
				if kyNext != "" {
					body += "\nNext: " + kyNext
				}
				if commit != "" {
					body += fmt.Sprintf("\nCommit: %s (%s)", commit, branch)
				}
				mirror := map[string]any{
					"title":       "Checkpoint: " + headline,
					"content":     body,
					"tags":        []string{"checkpoint", "harness", "vibeauracle"},
					"workspaceId": ws,
				}
				if _, mirrorErr := kyCall(ctx, mgr, "mcp__kylrix__create_idea", mirror); mirrorErr != nil {
					fmt.Fprintf(os.Stderr, "warning: could not mirror checkpoint to workspace: %v\n", mirrorErr)
				}
			}
			return nil
		})
	},
}

var kylrixResumeCmd = &cobra.Command{
	Use:   "resume",
	Short: "Resume the agentic session and print its handoff brief",
	RunE: func(cmd *cobra.Command, args []string) error {
		return withKylrix(cmd.Context(), func(mgr *mcp.Manager) error {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			st := loadKylrixState()
			payload := map[string]any{}
			if st.WorkspaceID != "" {
				payload["workspaceId"] = st.WorkspaceID
			}
			if st.Repo != "" {
				payload["repo"] = st.Repo
			}
			if st.SessionID != "" {
				payload["sessionId"] = st.SessionID
			}
			out, err := kyCall(ctx, mgr, "mcp__kylrix__resume_agent_session", payload)
			if err != nil {
				return err
			}
			if id := extractID(out); id != "" && st.SessionID == "" {
				st.SessionID = id
				saveKylrixState(st)
			}
			fmt.Println(out)
			return nil
		})
	},
}

func init() {
	kylrixWorkspaceCmd.Flags().StringVar(&kyWorkspaceName, "name", "vibeauracle", "Workspace name")
	kylrixWorkspaceCmd.Flags().StringVar(&kyWorkspaceDesc, "description", "", "Workspace description")
	kylrixWorkspaceCmd.Flags().StringVar(&kyWorkspaceID, "id", "", "Use an explicit workspace id")

	kylrixIdeaCmd.Flags().StringVar(&kyContent, "content", "", "Markdown body")
	kylrixIdeaCmd.Flags().StringVar(&kyTags, "tags", "code,vibeauracle", "Comma-separated tags")
	kylrixIdeaCmd.Flags().StringVar(&kyWorkspaceID, "workspace", "", "Explicit workspace id")
	kylrixIdeaCmd.Flags().BoolVar(&kyPersonal, "personal", false, "Store as a personal idea instead of workspace-scoped")

	kylrixGoalCmd.Flags().StringVar(&kyDescription, "description", "", "Goal details")
	kylrixGoalCmd.Flags().StringVar(&kyPriority, "priority", "", "low|medium|high")
	kylrixGoalCmd.Flags().StringVar(&kyTags, "tags", "code,vibeauracle", "Comma-separated tags")
	kylrixGoalCmd.Flags().StringVar(&kyWorkspaceID, "workspace", "", "Explicit workspace id")
	kylrixGoalCmd.Flags().BoolVar(&kyPersonal, "personal", false, "Store as a personal goal instead of workspace-scoped")

	kylrixGoalsCmd.Flags().StringVar(&kyGoalWorkspace, "workspace", "", "Explicit workspace id")
	kylrixGoalsCmd.Flags().StringVar(&kyGoalFilter, "status", "", "Filter by status")

	kylrixCheckpointCmd.Flags().StringVar(&kyNext, "next", "", "Single next step")
	kylrixCheckpointCmd.Flags().StringVar(&kyKind, "kind", "progress", "progress|decision|handoff|milestone|blocker|note")
	kylrixCheckpointCmd.Flags().StringVar(&kyTitle, "title", "", "Short headline")
	kylrixCheckpointCmd.Flags().StringVar(&kySessionID, "session", "", "Explicit session id")
	kylrixCheckpointCmd.Flags().StringVar(&kyRepo, "repo", "", "Repo slug override")
	kylrixCheckpointCmd.Flags().BoolVar(&kyNoMirror, "no-mirror", false, "Do not mirror the checkpoint as a workspace idea")

	kylrixCmd.AddCommand(kylrixStatusCmd, kylrixWorkspaceCmd, kylrixIdeaCmd, kylrixGoalCmd, kylrixGoalsCmd, kylrixGoalStatusCmd, kylrixCheckpointCmd, kylrixResumeCmd)
	rootCmd.AddCommand(kylrixCmd)
}
