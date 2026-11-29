package capacity

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const cliSubcommandUsage = `capacity-test one-click orchestration (docs/DEVELOPMENT.md#容量验证):

  capacity-test plan validate --plan <plan.yaml> [--inventory <inventory.yaml>]
  capacity-test run --plan <plan.yaml> [--inventory <file>] [--secrets <file>] [--results capacity-results] [--fault-allow <file>] [--resume <runId>]
  capacity-test status --run <runId> [--results capacity-results]
  capacity-test stop --run <runId> [--force] [--results capacity-results]
  capacity-test report --run <runId> [--secrets <file>] [--results capacity-results]
  capacity-test compare --runs <id,id,...> [--instances id=n,...] [--results capacity-results] [--out <dir>]
  capacity-test serve --listen 127.0.0.1:7080 --inventories <dir> --token-ref <name> [--secrets <file>] [--results capacity-results] [--fault-allow <file>]
  capacity-test serve --self --listen :7080 --results <dir>     # capacity module: settings from IOT_CAPACITY_* variables
  capacity-test agent --listen :7070 --token-ref <name> [--secrets <file>] [--name <agent>] [--fault-allow <file>]
`

// RunCLI executes the capacity-test command-line entrypoint and returns an exit code.
func RunCLI(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, cliSubcommandUsage)
		return 2
	}
	var err error
	switch args[0] {
	case "plan":
		if len(args) < 2 || args[1] != "validate" {
			err = errors.New("usage: capacity-test plan validate --plan <file>")
		} else {
			err = cliPlanValidate(args[2:])
		}
	case "run":
		err = cliRunCmd(args[1:])
	case "status":
		err = cliStatusCmd(args[1:])
	case "stop":
		err = cliStopCmd(args[1:])
	case "report":
		err = cliReportCmd(args[1:])
	case "agent":
		err = cliAgentCmd(args[1:])
	case "serve":
		err = cliServeCmd(args[1:])
	case "compare":
		err = cliCompareCmd(args[1:])
	case "help", "--help", "-h":
		fmt.Print(cliSubcommandUsage)
		return 0
	default:
		fmt.Fprint(os.Stderr, cliSubcommandUsage)
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 2
	}
	return 0
}

func newCLIFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, cliSubcommandUsage) }
	return fs
}

func cliPlanValidate(args []string) error {
	fs := newCLIFlags("plan validate")
	planPath := fs.String("plan", "", "plan file")
	invPath := fs.String("inventory", "", "inventory file (default: target.inventoryRef)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	p, err := LoadPlan(*planPath)
	if err != nil {
		return err
	}
	if err = p.Validate(); err != nil {
		return fmt.Errorf("plan is invalid:\n%w", err)
	}
	inv := *invPath
	if inv == "" {
		inv = ResolveRef(*planPath, p.Target.InventoryRef)
	}
	if inv != "" {
		if _, err = LoadInventory(inv); err != nil {
			return err
		}
	}
	_, hash, _ := p.Sanitized()
	fmt.Printf("plan %s is valid (preset %s, suite %s, hash %s)\n", p.Name, p.Preset, p.Suite, hash[:12])
	fmt.Printf("per-device allowance caps the mixed rate at %.0f msg/s; budget caps it at %.0f msg/s\n", p.MaxRateForDevices(), p.Budget.MaximumMessagesPerSecond)
	if inv == "" {
		fmt.Println("no inventory checked (set target.inventoryRef or --inventory)")
	}
	return nil
}

func cliSourceCommit() string {
	out, err := exec.Command("git", "rev-parse", "--short=12", "HEAD").Output()
	if err != nil {
		return ""
	}
	commit := strings.TrimSpace(string(out))
	if st, err := exec.Command("git", "status", "--porcelain", "--untracked-files=no").Output(); err == nil && len(strings.TrimSpace(string(st))) > 0 {
		commit += "-dirty"
	}
	return commit
}

func cliRunCmd(args []string) error {
	fs := newCLIFlags("run")
	opt := RunOptions{Log: os.Stdout}
	fs.StringVar(&opt.PlanPath, "plan", "", "plan file")
	fs.StringVar(&opt.InventoryPath, "inventory", "", "inventory file (default: target.inventoryRef)")
	fs.StringVar(&opt.SecretsPath, "secrets", "", "private secrets file (name: value, mode 0600)")
	fs.StringVar(&opt.ResultsDir, "results", "capacity-results", "results directory")
	fs.StringVar(&opt.WorkDir, "work-dir", "", "private work directory for fixture credentials (default <results>/.work)")
	faultAllow := fs.String("fault-allow", "", "fault allowlist for in-process agents (resilience preset)")
	fs.StringVar(&opt.ResumeRunID, "resume", "", "continue an interrupted run (same plan): completed steps are replayed, agents get the next generation")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *faultAllow != "" {
		allow, err := LoadFaultAllowlist(*faultAllow)
		if err != nil {
			return err
		}
		opt.FaultAllow = allow
	}
	opt.SourceCommit = cliSourceCommit()
	var current atomic.Value
	opt.OnStart = func(id string) { current.Store(id) }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt)
	defer signal.Stop(sig)
	go func() {
		<-sig
		fmt.Println("stopping: no new load, finishing in-flight requests, drain, verify, report (Ctrl-C again to skip the drain)")
		cancel()
		<-sig
		if id, _ := current.Load().(string); id != "" {
			_ = RequestStop(opt.ResultsDir, id, true)
		}
	}()
	runID, err := Run(ctx, opt)
	if runID != "" {
		dir := filepath.Join(opt.ResultsDir, runID)
		fmt.Printf("run %s finished; report: %s\n", runID, filepath.Join(dir, "report.html"))
		if b, rerr := os.ReadFile(filepath.Join(dir, "summary.json")); rerr == nil {
			var s Summary
			if json.Unmarshal(b, &s) == nil {
				fmt.Printf("execution=%s verdict=%s %s evidenceComplete=%v\n", s.ExecutionStatus, s.Verdict, s.VerdictReason, s.EvidenceComplete)
			}
		}
	}
	return err
}

func cliStatusCmd(args []string) error {
	fs := newCLIFlags("status")
	run := fs.String("run", "", "run ID")
	results := fs.String("results", "capacity-results", "results directory")
	asJSON := fs.Bool("json", false, "print state.json")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := ReadState(*results, *run)
	if err != nil {
		return err
	}
	st, _ = InterruptedState(st, time.Now())
	if *asJSON {
		b, _ := json.MarshalIndent(st, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	fmt.Printf("run %s  status %s  updated %s\n", st.RunID, st.Status, time.UnixMilli(st.UpdatedAt).Format(time.RFC3339))
	if st.Message != "" {
		fmt.Println("  ", st.Message)
	}
	if st.PhaseID != "" {
		fmt.Printf("  current %s target %.1f msg/s, measuring %s – %s\n", st.PhaseID, st.TargetRate, time.UnixMilli(st.MeasureFrom).Format("15:04:05"), time.UnixMilli(st.MeasureTo).Format("15:04:05"))
	}
	for _, a := range st.Agents {
		fmt.Printf("  agent %-12s lost=%v clock offset %.1fms ±%.1fms\n", a.Name, a.Lost, a.OffsetMS, a.UncertaintyMS)
	}
	for _, p := range st.Completed {
		fmt.Printf("  done %-24s %8.1f msg/s  %s %s\n", p.PhaseID, p.Rate, p.Verdict, p.StopReason)
	}
	return nil
}

func cliStopCmd(args []string) error {
	fs := newCLIFlags("stop")
	run := fs.String("run", "", "run ID")
	results := fs.String("results", "capacity-results", "results directory")
	force := fs.Bool("force", false, "skip the drain after stopping load")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := RequestStop(*results, *run, *force); err != nil {
		return err
	}
	fmt.Println("stop requested; the controller stops new load, then drains, verifies and writes a partial report")
	return nil
}

func cliReportCmd(args []string) error {
	fs := newCLIFlags("report")
	run := fs.String("run", "", "run ID")
	results := fs.String("results", "capacity-results", "results directory")
	secretsPath := fs.String("secrets", "", "secrets file, to verify no secret leaked into the report")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var values []string
	if *secretsPath != "" {
		s, err := LoadSecrets(*secretsPath)
		if err != nil {
			return err
		}
		values = s.AllValues()
	}
	dir := filepath.Join(*results, *run)
	if err := GenerateReport(dir, values); err != nil {
		return err
	}
	fmt.Println("report regenerated from evidence:", filepath.Join(dir, "report.html"))
	return nil
}

func cliAgentCmd(args []string) error {
	fs := newCLIFlags("agent")
	listen := fs.String("listen", ":7070", "listen address for the controller channel")
	tokenRef := fs.String("token-ref", "", "secret reference of the shared agent token")
	secretsPath := fs.String("secrets", "", "private secrets file")
	name := fs.String("name", "", "agent name (default hostname)")
	workDir := fs.String("work-dir", "capacity-agent", "local ledger directory")
	faultAllow := fs.String("fault-allow", "", "allowlist of fault actions this agent may run (name -> inject/recover argv, mode 0600)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	s, err := LoadSecrets(*secretsPath)
	if err != nil {
		return err
	}
	token, err := s.Get(*tokenRef)
	if err != nil {
		return err
	}
	if *name == "" {
		*name, _ = os.Hostname()
	}
	w := NewWorker(*name, *workDir)
	if *faultAllow != "" {
		allow, err := LoadFaultAllowlist(*faultAllow)
		if err != nil {
			return err
		}
		w.SetFaults(allow)
		fmt.Printf("fault actions allowed: %s\n", strings.Join(allow.Names(), ", "))
	}
	srv := &http.Server{Addr: *listen, Handler: AgentHandler(w, token), ReadHeaderTimeout: 10 * time.Second}
	fmt.Printf("capacity agent %s listening on %s (ledgers in %s)\n", *name, *listen, *workDir)
	return srv.ListenAndServe()
}

func cliServeCmd(args []string) error {
	fs := newCLIFlags("serve")
	listen := fs.String("listen", "127.0.0.1:7080", "listen address (keep it private: only the platform API calls it)")
	invDir := fs.String("inventories", "", "directory of trusted inventory files (<environment>.yaml)")
	self := fs.Bool("self", false, "capacity module mode: one environment \"self\" from IOT_CAPACITY_* variables, service token from IOT_CAPACITY_SERVICE_TOKEN; no inventory or secrets file")
	results := fs.String("results", "capacity-results", "results directory")
	secretsPath := fs.String("secrets", "", "private secrets file used by runs")
	tokenRef := fs.String("token-ref", "", "secret reference of the service token shared with the platform")
	faultAllow := fs.String("fault-allow", "", "fault allowlist for in-process agents")
	if err := fs.Parse(args); err != nil {
		return err
	}
	opt := ServeOptions{InventoryDir: *invDir, ResultsDir: *results, SecretsPath: *secretsPath, SourceCommit: cliSourceCommit(), Log: os.Stdout}
	if *self {
		env, err := SelfEnvironmentFromEnv(os.Getenv)
		if err != nil {
			return err
		}
		opt.Self = &env
		opt.Token = strings.TrimSpace(os.Getenv("IOT_CAPACITY_SERVICE_TOKEN"))
	} else {
		if *invDir == "" {
			return errors.New("--inventories is required (or --self for the capacity module)")
		}
		s, err := LoadSecrets(*secretsPath)
		if err != nil {
			return err
		}
		if opt.Token, err = s.Get(*tokenRef); err != nil {
			return err
		}
	}
	if len(opt.Token) < 32 {
		return errors.New("the service token must have at least 32 characters")
	}
	if *faultAllow != "" {
		var err error
		if opt.FaultAllow, err = LoadFaultAllowlist(*faultAllow); err != nil {
			return err
		}
	}
	svc := NewService(opt)
	srv := &http.Server{Addr: *listen, Handler: svc.Handler(), ReadHeaderTimeout: 10 * time.Second}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		fmt.Println("stopping: the active run is asked to stop and write its report")
		svc.Shutdown(10 * time.Minute)
		_ = srv.Close()
	}()
	where := *invDir
	if *self {
		where = "self (this platform)"
	}
	fmt.Printf("capacity controller service on %s (environments %s, results %s)\n", *listen, where, *results)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func cliCompareCmd(args []string) error {
	fs := newCLIFlags("compare")
	results := fs.String("results", "capacity-results", "results directory")
	runs := fs.String("runs", "", "comma-separated run IDs")
	inst := fs.String("instances", "", "instance count per run, e.g. cap-...=1,cap-...=2 (default: platform metrics targets)")
	out := fs.String("out", "", "output directory (default <results>/compare-<time>)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ids := strings.Split(*runs, ",")
	instances := map[string]int{}
	for _, kv := range strings.Split(*inst, ",") {
		if k, v, ok := strings.Cut(strings.TrimSpace(kv), "="); ok {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return fmt.Errorf("invalid instance count %q", kv)
			}
			instances[k] = n
		}
	}
	c, err := Compare(*results, ids, instances)
	if err != nil {
		return err
	}
	if *out == "" {
		*out = filepath.Join(*results, "compare-"+time.Now().UTC().Format("20060102-150405"))
	}
	if err = WriteComparison(*out, c); err != nil {
		return err
	}
	fmt.Printf("comparison written to %s (comparable=%v)\n", *out, c.Comparable)
	for _, p := range c.Scaling {
		fmt.Printf("  n=%d capacity=%.1f speedup=%.2fx efficiency=%.0f%%\n", p.Instances, p.Capacity, p.Speedup, p.Efficiency*100)
	}
	for _, r := range c.Reasons {
		fmt.Println("  -", r)
	}
	return nil
}
