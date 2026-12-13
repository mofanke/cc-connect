package antigravity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

const agyQuotaPanel = `Account: [redacted]
GEMINI MODELS
  Models within this group: Gemini 4 Neon, Gemini 4 Carbon
  Weekly Limit Remaining
    [████░] 93.83%
    Refreshes in 153h 22m
  Five Hour Limit Remaining
    [████░] 89.84%
    Refreshes in 22m
CLAUDE AND GPT MODELS
  Models within this group: Claude Opus 5.5, GPT-OSS 120B
  Weekly Limit Remaining
    [█████] 100.00%
    Quota available
  Five Hour Limit Remaining
    [█████] 100.00%
    Quota available
Within each group, models share a weekly limit
`

func TestAGYUsageReporterCapability(t *testing.T) {
	var agent core.Agent = &Agent{}
	if _, ok := agent.(core.UsageReporter); !ok {
		t.Fatal("AGY must support the connector /usage command")
	}
}

func TestParseAGYUsageReport_GroupsAndResetTimes(t *testing.T) {
	r, err := parseAGYUsageReport(agyQuotaPanel)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Grouped || len(r.Buckets) != 2 || r.Email != "" || r.AccountID != "" || r.UserID != "" {
		t.Fatal("expected grouped quotas without account identifiers")
	}
	weekly, hourly := r.Buckets[0].Windows[0], r.Buckets[0].Windows[1]
	if weekly.UsedPercent != 6 || weekly.ResetAfterSeconds != 552120 || weekly.WindowSeconds != 604800 {
		t.Fatalf("weekly window: %+v", weekly)
	}
	if hourly.UsedPercent != 10 || hourly.ResetAfterSeconds != 1320 || hourly.WindowSeconds != 18000 {
		t.Fatalf("five-hour window: %+v", hourly)
	}
	for _, w := range r.Buckets[1].Windows {
		if w.UsedPercent != 0 || w.ResetAfterSeconds != 0 {
			t.Fatalf("available quota: %+v", w)
		}
	}
}

func TestParseAGYUsageReport_RejectsIncompleteOrInvalidPanels(t *testing.T) {
	for _, panel := range []string{
		"", "not logged in", strings.Split(agyQuotaPanel, "CLAUDE AND GPT MODELS")[0],
		strings.ReplaceAll(agyQuotaPanel, "93.83%", ""),
		strings.ReplaceAll(agyQuotaPanel, "93.83%", "193.83%"),
		strings.ReplaceAll(agyQuotaPanel, "Refreshes in 22m", "Refreshes in unknown"),
		strings.ReplaceAll(agyQuotaPanel, "Quota available", "Loading..."),
	} {
		if _, err := parseAGYUsageReport(panel); err == nil {
			t.Fatal("incomplete or malformed panel must not produce quota data")
		}
	}
}

func TestParseAGYUsageReport_DepletedQuota(t *testing.T) {
	r, err := parseAGYUsageReport(strings.ReplaceAll(agyQuotaPanel, "89.84%", "0.00%"))
	if err != nil {
		t.Fatal(err)
	}
	if r.Buckets[0].Allowed || !r.Buckets[0].LimitReached || r.Buckets[0].Windows[1].UsedPercent != 100 {
		t.Fatal("zero remaining quota must be marked depleted")
	}
}

func TestAGYGetUsage_Cancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a := &Agent{cmd: "true", activeIdx: -1}
	_, err := a.GetUsage(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled probe: %v", err)
	}
}

func TestAGYUsageTmuxHelper(t *testing.T) {
	if os.Getenv("GO_WANT_AGY_USAGE_HELPER") != "1" {
		return
	}
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	args = args[1:]
	if len(args) < 5 || args[0] != "-S" || os.Getenv("USAGE_ENV") != "session" || os.Getenv("CONFIG_ONLY") != "yes" || os.Getenv("GEMINI_API_KEY") != "fixture-provider" {
		os.Exit(2)
	}
	f, err := os.OpenFile(os.Getenv("USAGE_EVENTS"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(3)
	}
	_, _ = fmt.Fprintln(f, args[4]+" "+args[1])
	_ = f.Close()
	if args[4] == "new-session" {
		for i, arg := range args {
			if arg == "-c" && args[i+1] != os.Getenv("EXPECTED_WORKDIR") {
				os.Exit(4)
			}
		}
		if args[len(args)-2] != "--mode" || args[len(args)-1] != "plan" {
			os.Exit(5)
		}
	}
	if args[4] == "capture-pane" {
		_, _ = fmt.Fprint(os.Stdout, agyQuotaPanel)
	}
	os.Exit(0)
}

func TestAGYGetUsage_EnvironmentWorkspaceAndCleanup(t *testing.T) {
	dir := t.TempDir()
	tmux := filepath.Join(dir, "tmux")
	wrapper := "#!/bin/sh\nexec " + strconv.Quote(os.Args[0]) + " -test.run=^TestAGYUsageTmuxHelper$ -- \"$@\"\n"
	if err := os.WriteFile(tmux, []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	events := filepath.Join(dir, "events")
	a := &Agent{cmd: "true", workDir: dir, activeIdx: 0,
		configEnv: []string{"GO_WANT_AGY_USAGE_HELPER=1", "GORACE=atexit_sleep_ms=0", "USAGE_ENV=config", "CONFIG_ONLY=yes", "USAGE_EVENTS=" + events, "EXPECTED_WORKDIR=" + dir},
		providers: []core.ProviderConfig{{APIKey: "fixture-provider"}}, sessionEnv: []string{"USAGE_ENV=session"}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := a.GetUsage(ctx); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(events)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if !strings.HasPrefix(lines[0], "new-session ") || !strings.HasPrefix(lines[len(lines)-1], "kill-server ") {
		t.Fatal("probe must clean up its own terminal server")
	}
	socket := strings.SplitN(lines[0], " ", 2)[1]
	if _, err := os.Stat(filepath.Dir(socket)); !os.IsNotExist(err) {
		t.Fatal("probe directory must be removed")
	}
	ctx, cancelShort := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancelShort()
	if _, err := a.GetUsage(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: %v", err)
	}
	data, _ = os.ReadFile(events)
	if strings.Count(string(data), "kill-server ") != 2 {
		t.Fatal("timed out probe must also clean up")
	}
}

func TestAGYGetUsageSmoke(t *testing.T) {
	if os.Getenv("CC_CONNECT_SMOKE_AGY_USAGE") == "" {
		t.Skip("set CC_CONNECT_SMOKE_AGY_USAGE=1 to query the real AGY account")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a := &Agent{cmd: "agy", workDir: os.Getenv("CC_CONNECT_AGY_USAGE_WORK_DIR"), activeIdx: -1}
	r, err := a.GetUsage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Buckets) != 2 || r.Email != "" {
		t.Fatal("expected both quota groups with no account identifiers")
	}
	for _, group := range r.Buckets {
		for _, w := range group.Windows {
			t.Logf("%s: window=%ds remaining=%d%% reset_in=%ds", group.Name, w.WindowSeconds, 100-w.UsedPercent, w.ResetAfterSeconds)
		}
	}
}
