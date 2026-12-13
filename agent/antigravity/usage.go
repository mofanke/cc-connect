package antigravity

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

var _ core.UsageReporter = (*Agent)(nil)

var agyUsagePercent = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)%`)

// GetUsage reads the CLI's account quota panel without sending a model prompt.
// An isolated tmux server handles terminal redraws and is removed after each query.
func (a *Agent) GetUsage(ctx context.Context) (*core.UsageReport, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		return nil, fmt.Errorf("antigravity: /usage requires tmux; install tmux on the connector host")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "cc-connect-agy-usage-*")
	if err != nil {
		return nil, fmt.Errorf("antigravity: create usage probe directory: %w", err)
	}
	defer os.RemoveAll(dir)

	a.mu.RLock()
	bin := a.cmd
	workDir := a.workDir
	cliArgs := append([]string(nil), a.cliExtraArgs...)
	env := append([]string(nil), a.configEnv...)
	env = append(env, a.providerEnvLocked()...)
	env = append(env, a.sessionEnv...)
	a.mu.RUnlock()
	if bin == "" {
		bin = "agy"
	}
	if workDir == "" {
		workDir, err = os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("antigravity: resolve usage workspace: %w", err)
		}
	}
	if _, err := exec.LookPath(bin); err != nil {
		return nil, fmt.Errorf("antigravity: usage CLI not found: %w", err)
	}
	env = core.MergeEnv(os.Environ(), env)
	socket := filepath.Join(dir, "tmux.sock")
	run := func(runCtx context.Context, args ...string) (string, error) {
		cmd := exec.CommandContext(runCtx, "tmux", append([]string{"-S", socket, "-f", os.DevNull}, args...)...)
		cmd.Env = env
		out, err := cmd.Output()
		if runCtx.Err() != nil {
			return "", runCtx.Err()
		}
		// Never include stderr or the captured account panel in errors.
		return string(out), err
	}
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cleanupCancel()
		if _, err := run(cleanupCtx, "kill-server"); err != nil && ctx.Err() == nil {
			slog.Debug("antigravity: usage probe cleanup", "error", err)
		}
	}()
	args := []string{"new-session", "-d", "-s", "usage", "-x", "240", "-y", "100", "-c", workDir, bin}
	args = append(args, cliArgs...)
	args = append(args, "--mode", "plan")
	if _, err := run(ctx, args...); err != nil {
		return nil, fmt.Errorf("antigravity: start usage probe: %w", err)
	}
	started := time.Now()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	dismissed, sentUsage := false, false
	for {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("antigravity: waiting for /usage panel: %w", ctx.Err())
		case <-ticker.C:
			elapsed := time.Since(started)
			if !dismissed && elapsed >= 2*time.Second {
				if _, err := run(ctx, "send-keys", "-t", "usage", "Escape"); err != nil {
					return nil, fmt.Errorf("antigravity: dismiss usage welcome panel: %w", err)
				}
				dismissed = true
			}
			if !sentUsage && elapsed >= 3*time.Second {
				if _, err := run(ctx, "send-keys", "-t", "usage", "/usage", "Enter"); err != nil {
					return nil, fmt.Errorf("antigravity: open usage panel: %w", err)
				}
				sentUsage = true
			}
			if !sentUsage {
				continue
			}
			panel, err := run(ctx, "capture-pane", "-t", "usage", "-p")
			if err != nil {
				return nil, fmt.Errorf("antigravity: read usage panel: %w", err)
			}
			if report, err := parseAGYUsageReport(panel); err == nil {
				return report, nil
			}
		}
	}
}

func parseAGYUsageReport(panel string) (*core.UsageReport, error) {
	report := &core.UsageReport{Provider: "Antigravity", Grouped: true}
	var bucket *core.UsageBucket
	var window *core.UsageWindow
	hasPercent, hasReset := false, false
	finishWindow := func() error {
		if window != nil {
			if !hasPercent || !hasReset {
				return fmt.Errorf("antigravity: incomplete quota window")
			}
			bucket.Windows = append(bucket.Windows, *window)
			window = nil
		}
		return nil
	}
	for _, raw := range strings.Split(panel, "\n") {
		line := strings.TrimSpace(strings.Trim(strings.TrimSpace(raw), "│"))
		if strings.HasSuffix(line, " MODELS") && line == strings.ToUpper(line) {
			if err := finishWindow(); err != nil {
				return nil, err
			}
			report.Buckets = append(report.Buckets, core.UsageBucket{Name: line, Allowed: true})
			bucket = &report.Buckets[len(report.Buckets)-1]
			continue
		}
		if bucket == nil {
			continue // Account identifiers and unrelated terminal output are discarded.
		}
		seconds := 0
		switch line {
		case "Weekly Limit Remaining":
			seconds = 7 * 24 * 60 * 60
		case "Five Hour Limit Remaining":
			seconds = 5 * 60 * 60
		}
		if seconds != 0 {
			if err := finishWindow(); err != nil {
				return nil, err
			}
			window = &core.UsageWindow{WindowSeconds: seconds}
			hasPercent, hasReset = false, false
			continue
		}
		if window == nil {
			continue
		}
		if match := agyUsagePercent.FindStringSubmatch(line); match != nil {
			remaining, err := strconv.ParseFloat(match[1], 64)
			if err != nil || remaining < 0 || remaining > 100 {
				return nil, fmt.Errorf("antigravity: invalid quota percentage")
			}
			window.UsedPercent = int(math.Round(100 - remaining))
			hasPercent = true
			if remaining == 0 {
				bucket.Allowed, bucket.LimitReached = false, true
			}
		}
		if strings.HasPrefix(line, "Refreshes in ") {
			d, err := time.ParseDuration(strings.ReplaceAll(strings.TrimPrefix(line, "Refreshes in "), " ", ""))
			if err != nil || d < 0 {
				return nil, fmt.Errorf("antigravity: invalid quota reset duration")
			}
			window.ResetAfterSeconds = int(d.Seconds())
			hasReset = true
		} else if line == "Quota available" {
			hasReset = true
		}
	}
	if err := finishWindow(); err != nil {
		return nil, err
	}
	// Both groups and both windows must arrive before a partial redraw is accepted.
	if len(report.Buckets) < 2 {
		return nil, fmt.Errorf("antigravity: quota groups not available")
	}
	for _, group := range report.Buckets {
		if len(group.Windows) != 2 || group.Windows[0].WindowSeconds == group.Windows[1].WindowSeconds {
			return nil, fmt.Errorf("antigravity: incomplete quota group")
		}
	}
	return report, nil
}
