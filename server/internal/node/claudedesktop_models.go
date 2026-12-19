package node

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/agentexec/claude/desktop"
	"github.com/nwverse/persona/server/internal/proto"
)

// Claude Desktop's model list (claude-desktop launcher and sessions of source claude_desktop):
//  1. When Claude / Claude-3p has an active gateway profile in configLibrary (_meta.json -> appliedId -> <appliedId>.json),
//     query <inferenceGatewayBaseUrl>/v1/models with that profile's credentials, filter by inferenceModels when non-empty,
//     apply labelOverride / display_name / supported_reasoning_levels, and mark the opus family default (or first entry)
//     as default — matching Claude Desktop's gateway profile behavior. Never expose or log inferenceGatewayApiKey.
//  2. If /v1/models is unreachable, fall back to static inferenceModels entries from the active profile.
//  3. When no configLibrary profile is active (first-party Claude Desktop login), ask the desktop CLI (or PATH claude)
//     via headless claudeModelList.
//
// The config parsing, fingerprinting and model mapping live in
// agentexec/claude/desktop; this file keeps the node cache, HTTP transport,
// credential handling and the headless CLI probe.

var desktopGatewayModelsTimeout = desktop.GatewayModelsTimeout

// desktopAppConfig is the active gateway profile; the core owns its fields.
type desktopAppConfig = desktop.AppConfig

// activeDesktopAppConfig returns the active configLibrary gateway profile.
func activeDesktopAppConfig(dirs []string) (desktopAppConfig, string, bool) {
	return desktop.ActiveAppConfig(dirs)
}

// staticDesktopProfileModels maps a profile's configured models for the
// gateway-unreachable fallback.
func staticDesktopProfileModels(cfg desktopAppConfig) []proto.AgentModel {
	return desktop.StaticProfileModels(cfg)
}

func desktopClaudeExecutable(home string) (string, error) {
	if exe, err := desktopClaudeCLI(); err == nil {
		return exe, nil
	}
	for _, cli := range claudeDesktopCLIsIn(runtime.GOOS, claudeDesktopDirs(home)) {
		if _, _, err := desktopClaudeProgram(cli); err == nil {
			return cli, nil
		}
	}
	return "", fmt.Errorf("claude executable not found")
}

func (n *Node) claudeDesktopLauncherModels(ctx context.Context, refresh bool) (proto.LauncherModels, error) {
	cfg, fp, hasProfile := activeDesktopAppConfig(claudeDesktopDirs(n.home))
	key := n.home + "\x00" + claudeDesktopLauncher + "\x00" + fp
	launcherModelsCache.Lock()
	at, ok := launcherModelsCache.at[key]
	cached := launcherModelsCache.got[key]
	launcherModelsCache.Unlock()
	ask := func() (any, error) {
		res := proto.LauncherModels{Agent: "claude", Models: []proto.AgentModel{}}
		switch {
		case hasProfile:
			res.Models = n.fetchDesktopProfileModels(ctx, cfg)
		default:
			if models, err := n.listDesktopCLIModels(ctx); err == nil {
				res.Models = models
			}
		}
		launcherModelsCache.Lock()
		if len(launcherModelsCache.got) > 64 {
			launcherModelsCache.at, launcherModelsCache.got = map[string]time.Time{}, map[string]proto.LauncherModels{}
		}
		launcherModelsCache.at[key], launcherModelsCache.got[key] = time.Now(), res
		launcherModelsCache.Unlock()
		return res, nil
	}
	if ok && !refresh {
		switch age := time.Since(at); {
		case age < launcherModelsTTL:
			return cached, nil
		case age < launcherModelsStale:
			launcherModelsCache.flight.DoChan(key, ask)
			return cached, nil
		}
	}
	v, err, _ := launcherModelsCache.flight.Do(key, ask)
	if err != nil {
		return proto.LauncherModels{}, err
	}
	return v.(proto.LauncherModels), nil
}

func (n *Node) fetchDesktopProfileModels(ctx context.Context, cfg desktopAppConfig) []proto.AgentModel {
	if models := n.queryDesktopGatewayModels(ctx, cfg); len(models) > 0 {
		return models
	}
	return staticDesktopProfileModels(cfg)
}

func (n *Node) queryDesktopGatewayModels(ctx context.Context, cfg desktopAppConfig) []proto.AgentModel {
	base := strings.TrimRight(cfg.BaseURL(), "/")
	if base == "" || cfg.APIKey() == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), desktopGatewayModelsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/models", nil)
	if err != nil {
		return nil
	}
	apiKey := cfg.APIKey()
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("User-Agent", "claude-desktop")
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	resp, err := gatewayClient(env).Do(req)
	if err != nil {
		n.logf("launcher %s: desktop gateway model list: %v", claudeDesktopLauncher, redactSecrets(err.Error()))
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		n.logf("launcher %s: desktop gateway model list answered %d", claudeDesktopLauncher, resp.StatusCode)
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil
	}
	return desktop.MapGatewayModels(body, cfg)
}

func (n *Node) listDesktopCLIModels(ctx context.Context) ([]proto.AgentModel, error) {
	exe, err := desktopClaudeExecutable(n.home)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "persona-desktop-models-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	ours := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(ours, []byte(`{"disableAllHooks":true}`), 0o600); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), launcherModelsTimeout)
	defer cancel()
	program, prefix, err := desktopClaudeProgram(exe)
	if err != nil {
		return nil, err
	}
	argv := append(prefix, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--settings", ours)
	cmd := exec.CommandContext(ctx, program, argv...)
	cmd.Dir = dir
	cmd.Env = desktopSeedEnv(os.Environ())
	killGroupOnCancel(cmd)
	prepareDesktopChild(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		_ = cmd.Cancel()
		_ = cmd.Wait()
	}()
	type result struct {
		models []proto.AgentModel
		err    error
	}
	done := make(chan result, 1)
	go func() {
		models, err := claudeModelList(stdin, stdout)
		done <- result{models, err}
	}()
	select {
	case r := <-done:
		return r.models, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
