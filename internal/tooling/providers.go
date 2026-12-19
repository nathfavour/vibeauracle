package tooling

import (
	"context"

	"github.com/nathfavour/vibeauracle/sys"
)

// SystemProvider provides core tools built into the system.
type SystemProvider struct {
	fs      sys.FS
	monitor *sys.Monitor
	guard   *SecurityGuard
	lspMgr  *LSPManager
}

func NewSystemProvider(f sys.FS, m *sys.Monitor, guard *SecurityGuard, lsp *LSPManager) *SystemProvider {
	return &SystemProvider{fs: f, monitor: m, guard: guard, lspMgr: lsp}
}

func (p *SystemProvider) Name() string { return "system" }

func (p *SystemProvider) Provide(ctx context.Context) ([]Tool, error) {
	tools := []Tool{
		NewReadFileTool(p.fs),
		NewWriteFileTool(p.fs),
		NewEditFileTool(p.fs),
		NewPatchTool(p.fs),
		NewListFilesTool(p.fs),
		NewListDirTool(p.fs),
		NewFileStatsTool(p.fs),
		NewTraversalTool(p.fs),
		&ShellExecTool{},
		&GrepTool{},
		&SCMStatusTool{},
		&SCMAddTool{},
		&SCMCommitTool{},
		&SCMPullRequestTool{},
		&SCMIssueManageTool{},
		&SCMMergeCheckTool{},
		&GitHubRemoteTaskTool{},
		&GitHubExtensionTool{},
		&TesterTool{},
		NewSystemInfoTool(p.monitor),
		&DeviceDeepDiveTool{},
		&FetchURLTool{},
		&WebSearchTool{},
		&GHSearchTool{},
		&LangDetectTool{},
		&LangOutlineTool{},
		&LangIndexTool{},
		&LangCheckTool{},
	}

	if p.lspMgr != nil {
		tools = append(tools, NewLSPDefinitionTool(p.lspMgr))
		tools = append(tools, NewLSPReferencesTool(p.lspMgr))
	}

	var secured []Tool
	for _, t := range tools {
		if p.guard != nil {
			secured = append(secured, WrapWithSecurity(t, p.guard))
		} else {
			secured = append(secured, t)
		}
	}

	return secured, nil
}

// Global Registry Setup
func Setup(f sys.FS, m *sys.Monitor, guard *SecurityGuard) *Registry {
	r := NewRegistry()

	// Initialize LSP Manager
	lspMgr := NewLSPManager("")

	// Register Providers
	r.RegisterProvider(NewSystemProvider(f, m, guard, lspMgr))

	// Explicitly Register the Wand (Discovery Tool) which needs the registry itself
	wand := NewToolDiscoveryTool(r)
	r.Register(wand)

	// Sync to load tools from providers
	_ = r.Sync(context.Background())
	return r
}
