package executor

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type commandCall struct {
	name string
	args []string
}

type fakeRunner struct {
	calls []commandCall
	fn    func(name string, args ...string) (string, string, error)
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (string, string, error) {
	f.calls = append(f.calls, commandCall{name: name, args: append([]string(nil), args...)})
	if f.fn != nil {
		return f.fn(name, args...)
	}
	return "", "", nil
}

func TestSlurmExecutorSubmitBuildsSbatchArgsAndWrapper(t *testing.T) {
	runner := &fakeRunner{fn: func(name string, args ...string) (string, string, error) {
		if name != "sbatch" {
			t.Fatalf("command = %q, want sbatch", name)
		}
		return "12345;cluster\n", "", nil
	}}
	dir := t.TempDir()
	e := NewSlurmExecutorWithRunner(SlurmConfig{
		Type:          SlurmNative,
		SubmitCommand: "sbatch",
		QueryCommand:  "sacct",
		Partition:     "batch",
		Account:       "co2m",
		Defaults:      ResourceRequest{CPUsPerTask: 2, MemGB: 8, Walltime: "PT30M"},
	}, runner, nil)
	submission, err := e.Submit(context.Background(), JobDescription{
		RunID:       "run-1",
		TaskID:      "task-1",
		RunRef:      "task-1/r0",
		StationID:   "station-1",
		WorkingRoot: dir,
		Executable:  "/opt/proc/run.sh",
		Args:        []string{"--task", "task-1"},
		Environment: map[string]string{"GEN_VERSION": "20251101T000003"},
		WindowStart: time.Unix(0, 0).UTC(),
		WindowEnd:   time.Unix(3600, 0).UTC(),
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if submission.SchedulerID != "12345" || submission.ExecutorType != SlurmNative {
		t.Fatalf("submission = %+v", submission)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("calls = %d", len(runner.calls))
	}
	args := runner.calls[0].args
	for _, want := range []string{
		"--parsable", "--job-name=vp-task-1-r0", "--partition=batch", "--account=co2m",
		"--cpus-per-task=2", "--mem=8G", "--time=00:30:00",
		"--output=" + filepath.Join(dir, "logs", "run_out.log"),
		"--error=" + filepath.Join(dir, "logs", "run_err.log"),
	} {
		if !contains(args, want) {
			t.Fatalf("sbatch args missing %q: %v", want, args)
		}
	}
	wrapperPath := args[len(args)-1]
	if wrapperPath != filepath.Join(dir, ".veriproc", "slurm-wrapper.sh") {
		t.Fatalf("wrapper path = %q", wrapperPath)
	}
	wrapper, err := os.ReadFile(wrapperPath)
	if err != nil {
		t.Fatalf("read wrapper: %v", err)
	}
	content := string(wrapper)
	for _, want := range []string{"export GEN_VERSION='20251101T000003'", "VERIPROC_RUN_DIR", ">> \"$WORKDIR/logs/run_out.log\"", ">> \"$WORKDIR/logs/run_err.log\"", ".exit_code", "trap handle_sigterm SIGTERM", "'/opt/proc/run.sh' \"${ARGS[@]}\"", "=== VeriProc run:", "SLURM_JOB_ID"} {
		if !strings.Contains(content, want) {
			t.Fatalf("wrapper missing %q:\n%s", want, content)
		}
	}
}

func TestSlurmExecutorDockerWrapper(t *testing.T) {
	runner := &fakeRunner{fn: func(string, ...string) (string, string, error) { return "67890\n", "", nil }}
	dir := t.TempDir()
	e := NewSlurmExecutorWithRunner(SlurmConfig{
		Type:          SlurmDocker,
		SubmitCommand: "sbatch",
		QueryCommand:  "sacct",
		Docker:        DockerDefaults{DefaultMounts: []string{"/shared:/shared"}, User: "host"},
	}, runner, nil)
	_, err := e.Submit(context.Background(), JobDescription{
		RunID:       "run-docker",
		TaskID:      "task-docker",
		RunRef:      "task-docker/r0",
		StationID:   "station-docker",
		WorkingRoot: dir,
		Executable:  "/work/run.sh",
		WindowStart: time.Unix(0, 0).UTC(),
		WindowEnd:   time.Unix(1, 0).UTC(),
		Container:   ContainerConfig{Image: "registry.example.test/proc:latest"},
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	wrapper, err := os.ReadFile(filepath.Join(dir, ".veriproc", "slurm-wrapper.sh"))
	if err != nil {
		t.Fatalf("read wrapper: %v", err)
	}
	content := string(wrapper)
	for _, want := range []string{"docker run --rm", "docker stop", "registry.example.test/proc:latest", "-v '/shared:/shared'", "-u \"$(id -u):$(id -g)\""} {
		if !strings.Contains(content, want) {
			t.Fatalf("docker wrapper missing %q:\n%s", want, content)
		}
	}
}

func TestSlurmExecutorDockerWrapperEntrypoint(t *testing.T) {
	runner := &fakeRunner{fn: func(string, ...string) (string, string, error) { return "67891\n", "", nil }}
	dir := t.TempDir()
	e := NewSlurmExecutorWithRunner(SlurmConfig{
		Type:          SlurmDocker,
		SubmitCommand: "sbatch",
		QueryCommand:  "sacct",
	}, runner, nil)
	_, err := e.Submit(context.Background(), JobDescription{
		RunID:       "run-ep",
		TaskID:      "task-ep",
		RunRef:      "task-ep/r0",
		StationID:   "station-ep",
		WorkingRoot: dir,
		Executable:  "/work/run.sh",
		WindowStart: time.Unix(0, 0).UTC(),
		WindowEnd:   time.Unix(1, 0).UTC(),
		Container:   ContainerConfig{Image: "registry.example.test/ipf:latest", Entrypoint: "/bin/sh"},
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	wrapper, err := os.ReadFile(filepath.Join(dir, ".veriproc", "slurm-wrapper.sh"))
	if err != nil {
		t.Fatalf("read wrapper: %v", err)
	}
	content := string(wrapper)
	if !strings.Contains(content, "--entrypoint '/bin/sh'") {
		t.Fatalf("docker wrapper missing --entrypoint:\n%s", content)
	}
	// The entrypoint flag must precede the image ref on the docker run line.
	epIdx := strings.Index(content, "--entrypoint")
	imgIdx := strings.Index(content, "'registry.example.test/ipf:latest'")
	if epIdx == -1 || imgIdx == -1 || epIdx > imgIdx {
		t.Fatalf("expected --entrypoint before image ref in wrapper:\n%s", content)
	}
}

func TestSlurmExecutorDockerWrapperMemoryCap(t *testing.T) {
	runner := &fakeRunner{fn: func(string, ...string) (string, string, error) { return "67892\n", "", nil }}
	dir := t.TempDir()
	e := NewSlurmExecutorWithRunner(SlurmConfig{
		Type:          SlurmDocker,
		SubmitCommand: "sbatch",
		QueryCommand:  "sacct",
	}, runner, nil)
	_, err := e.Submit(context.Background(), JobDescription{
		RunID:       "run-mem",
		TaskID:      "task-mem",
		RunRef:      "task-mem/r0",
		StationID:   "station-mem",
		WorkingRoot: dir,
		Executable:  "/work/run.sh",
		WindowStart: time.Unix(0, 0).UTC(),
		WindowEnd:   time.Unix(1, 0).UTC(),
		Container:   ContainerConfig{Image: "registry.example.test/proc:latest"},
		Resources:   ResourceRequest{MemGB: 80, EnforceContainerLimits: ptrBool(true)},
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	wrapper, err := os.ReadFile(filepath.Join(dir, ".veriproc", "slurm-wrapper.sh"))
	if err != nil {
		t.Fatalf("read wrapper: %v", err)
	}
	content := string(wrapper)
	if !strings.Contains(content, "--memory=80G") {
		t.Fatalf("docker wrapper missing --memory=80G:\n%s", content)
	}
	// The memory cap must precede the mounts and the image ref on the docker
	// run line (it is a flag, so it must not come after the image).
	memIdx := strings.Index(content, "--memory=80G")
	imgIdx := strings.Index(content, "'registry.example.test/proc:latest'")
	if memIdx == -1 || imgIdx == -1 || memIdx > imgIdx {
		t.Fatalf("expected --memory=80G before image ref in wrapper:\n%s", content)
	}
	// CPUs undeclared: no CPU cap even with enforcement enabled.
	if strings.Contains(content, "--cpus=") {
		t.Fatalf("docker wrapper must not set --cpus when cpus_per_task is unset:\n%s", content)
	}

	// Source of truth: sbatch must request the identical value.
	sbatchHas := contains(runner.calls[0].args, "--mem=80G")
	if !sbatchHas {
		t.Fatalf("sbatch args missing --mem=80G: %v", runner.calls[0].args)
	}
}

func TestSlurmExecutorDockerWrapperNoMemoryCapWhenMemGBZero(t *testing.T) {
	for _, tc := range []struct {
		name    string
		machine ResourceRequest
	}{
		{"zero mem_gb", ResourceRequest{MemGB: 0, EnforceContainerLimits: ptrBool(true)}},
		{"unset mem_gb", ResourceRequest{EnforceContainerLimits: ptrBool(true)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{fn: func(string, ...string) (string, string, error) { return "67893\n", "", nil }}
			dir := t.TempDir()
			e := NewSlurmExecutorWithRunner(SlurmConfig{
				Type:          SlurmDocker,
				SubmitCommand: "sbatch",
				QueryCommand:  "sacct",
			}, runner, nil)
			_, err := e.Submit(context.Background(), JobDescription{
				RunID:       "run-nomem",
				TaskID:      "task-nomem",
				RunRef:      "task-nomem/r0",
				StationID:   "station-nomem",
				WorkingRoot: dir,
				Executable:  "/work/run.sh",
				WindowStart: time.Unix(0, 0).UTC(),
				WindowEnd:   time.Unix(1, 0).UTC(),
				Container:   ContainerConfig{Image: "registry.example.test/proc:latest"},
				Resources:   tc.machine,
			})
			if err != nil {
				t.Fatalf("Submit: %v", err)
			}
			wrapper, err := os.ReadFile(filepath.Join(dir, ".veriproc", "slurm-wrapper.sh"))
			if err != nil {
				t.Fatalf("read wrapper: %v", err)
			}
			if strings.Contains(string(wrapper), "--memory") {
				t.Fatalf("docker wrapper must not set --memory when mem_gb is unset/zero:\n%s", string(wrapper))
			}
			for _, call := range runner.calls {
				if contains(call.args, "--mem=0G") {
					t.Fatalf("sbatch must not request --mem=0G: %v", call.args)
				}
			}
		})
	}
}

// TestSlurmExecutorDockerWrapperPropagatesContainerOOMExit executes the
// rendered wrapper with a stub docker that mimics a container killed by the
// cgroup OOM handler (docker run exits 137). The wrapper must fail loudly:
// exit 137 itself and record it in the .exit_code marker so the run finishes
// as failed instead of hanging.
func TestSlurmExecutorDockerWrapperPropagatesContainerOOMExit(t *testing.T) {
	runner := &fakeRunner{fn: func(string, ...string) (string, string, error) { return "67894\n", "", nil }}
	dir := t.TempDir()
	e := NewSlurmExecutorWithRunner(SlurmConfig{
		Type:          SlurmDocker,
		SubmitCommand: "sbatch",
		QueryCommand:  "sacct",
	}, runner, nil)
	_, err := e.Submit(context.Background(), JobDescription{
		RunID:       "run-oom",
		TaskID:      "task-oom",
		RunRef:      "task-oom/r0",
		StationID:   "station-oom",
		WorkingRoot: dir,
		Executable:  "/work/run.sh",
		WindowStart: time.Unix(0, 0).UTC(),
		WindowEnd:   time.Unix(1, 0).UTC(),
		Container:   ContainerConfig{Image: "registry.example.test/proc:latest"},
		Resources:   ResourceRequest{MemGB: 8, EnforceContainerLimits: ptrBool(true)},
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	wrapperPath := filepath.Join(dir, ".veriproc", "slurm-wrapper.sh")
	wrapper, err := os.ReadFile(wrapperPath)
	if err != nil {
		t.Fatalf("read wrapper: %v", err)
	}
	if !strings.Contains(string(wrapper), "--memory=8G") {
		t.Fatalf("docker wrapper missing --memory=8G:\n%s", string(wrapper))
	}

	// Stub docker: "run" simulates an OOM-killed container (exit 137); every
	// other subcommand (ps in the cleanup trap, stop) succeeds silently.
	stubDir := filepath.Join(dir, "stub-bin")
	if err := os.MkdirAll(stubDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stub := "#!/bin/sh\nif [ \"$1\" = \"run\" ]; then exit 137; fi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(stubDir, "docker"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", wrapperPath)
	cmd.Env = append(os.Environ(), "PATH="+stubDir+":"+os.Getenv("PATH"))
	var out, errBuf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errBuf
	runErr := cmd.Run()
	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			t.Fatalf("run wrapper: %v", runErr)
		}
	}
	if exitCode != 137 {
		t.Fatalf("wrapper exit code = %d, want 137 (stderr: %s)", exitCode, errBuf.String())
	}
	marker, err := os.ReadFile(filepath.Join(dir, ".exit_code"))
	if err != nil {
		t.Fatalf("read .exit_code: %v", err)
	}
	if strings.TrimSpace(string(marker)) != "137" {
		t.Fatalf(".exit_code = %q, want 137", string(marker))
	}
}

func TestSlurmExecutorDockerRequiresImage(t *testing.T) {
	e := NewSlurmExecutorWithRunner(SlurmConfig{Type: SlurmDocker}, &fakeRunner{}, nil)
	_, err := e.Submit(context.Background(), JobDescription{RunID: "r", WorkingRoot: t.TempDir(), Executable: "/bin/true"})
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestSlurmExecutorPollMapsSacctStates(t *testing.T) {
	runner := &fakeRunner{fn: func(name string, args ...string) (string, string, error) {
		if name != "sacct" {
			t.Fatalf("command = %q, want sacct", name)
		}
		return "FAILED|7:0|00:01:00|node1\n", "", nil
	}}
	e := NewSlurmExecutorWithRunner(SlurmConfig{Type: SlurmNative, QueryCommand: "sacct"}, runner, func() time.Time { return time.Unix(10, 0).UTC() })
	obs, err := e.Poll(context.Background(), "12345")
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if obs.Status != StatusFailed || obs.ExitCode != 7 || !strings.Contains(obs.NativeState, "FAILED") {
		t.Fatalf("obs = %+v", obs)
	}
	if obs.Node != "node1" {
		t.Fatalf("obs.Node = %q, want %q", obs.Node, "node1")
	}
}

func TestSlurmExecutorCancel(t *testing.T) {
	runner := &fakeRunner{}
	e := NewSlurmExecutorWithRunner(SlurmConfig{Type: SlurmNative, CancelCommand: "scancel"}, runner, nil)
	if err := e.Cancel(context.Background(), "12345"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if len(runner.calls) != 1 || runner.calls[0].name != "scancel" || runner.calls[0].args[0] != "12345" {
		t.Fatalf("calls = %+v", runner.calls)
	}
	unsupported := NewSlurmExecutorWithRunner(SlurmConfig{Type: SlurmNative}, &fakeRunner{}, nil)
	if err := unsupported.Cancel(context.Background(), "12345"); !errors.Is(err, ErrCancellationUnsupported) {
		t.Fatalf("err = %v", err)
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func ptrBool(b bool) *bool { return &b }

type enforceFlagCase struct {
	name        string
	instance    *bool
	station     *bool
	wantMemCap  bool
	wantCpusCap bool
}

// submitDocker renders the wrapper for a docker run with the given effective
// station resources (merging over the instance defaults) and returns the
// wrapper content plus the recorded sbatch args.
func submitDocker(t *testing.T, instance ResourceRequest, machine ResourceRequest) (string, []commandCall) {
	t.Helper()
	runner := &fakeRunner{fn: func(string, ...string) (string, string, error) { return "67901\n", "", nil }}
	dir := t.TempDir()
	e := NewSlurmExecutorWithRunner(SlurmConfig{
		Type:          SlurmDocker,
		SubmitCommand: "sbatch",
		QueryCommand:  "sacct",
		Defaults:      instance,
	}, runner, nil)
	_, err := e.Submit(context.Background(), JobDescription{
		RunID:       "run-enf",
		TaskID:      "task-enf",
		RunRef:      "task-enf/r0",
		StationID:   "station-enf",
		WorkingRoot: dir,
		Executable:  "/work/run.sh",
		WindowStart: time.Unix(0, 0).UTC(),
		WindowEnd:   time.Unix(1, 0).UTC(),
		Container:   ContainerConfig{Image: "registry.example.test/proc:latest"},
		Resources:   machine,
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	wrapper, err := os.ReadFile(filepath.Join(dir, ".veriproc", "slurm-wrapper.sh"))
	if err != nil {
		t.Fatalf("read wrapper: %v", err)
	}
	return string(wrapper), runner.calls
}

// TestSlurmExecutorDockerWrapperSizingOnlyWithoutEnforceFlag guards the
// historical contract: without enforce_container_limits, resources feed
// sbatch sizing only and the container runs uncapped.
func TestSlurmExecutorDockerWrapperSizingOnlyWithoutEnforceFlag(t *testing.T) {
	for _, flag := range []*bool{nil, ptrBool(false)} {
		wrapper, calls := submitDocker(t,
			ResourceRequest{},
			ResourceRequest{MemGB: 80, CPUsPerTask: 24, EnforceContainerLimits: flag},
		)
		if strings.Contains(wrapper, "--memory=") {
			t.Fatalf("docker wrapper must not set --memory without enforce flag:\n%s", wrapper)
		}
		if strings.Contains(wrapper, "--cpus=") {
			t.Fatalf("docker wrapper must not set --cpus without enforce flag:\n%s", wrapper)
		}
		// Sizing hints still reach sbatch.
		if !contains(calls[0].args, "--mem=80G") || !contains(calls[0].args, "--cpus-per-task=24") {
			t.Fatalf("sbatch sizing options missing: %v", calls[0].args)
		}
	}
}

// TestSlurmExecutorDockerWrapperCpuLimitApplied verifies --cpus= is emitted
// (before the image ref) when enforcement is enabled and cpus_per_task is set.
func TestSlurmExecutorDockerWrapperCpuLimitApplied(t *testing.T) {
	wrapper, calls := submitDocker(t,
		ResourceRequest{},
		ResourceRequest{MemGB: 80, CPUsPerTask: 24, EnforceContainerLimits: ptrBool(true)},
	)
	if !strings.Contains(wrapper, "--cpus=24") {
		t.Fatalf("docker wrapper missing --cpus=24:\n%s", wrapper)
	}
	cpusIdx := strings.Index(wrapper, "--cpus=24")
	imgIdx := strings.Index(wrapper, "'registry.example.test/proc:latest'")
	if cpusIdx == -1 || imgIdx == -1 || cpusIdx > imgIdx {
		t.Fatalf("expected --cpus=24 before image ref in wrapper:\n%s", wrapper)
	}
	// Source of truth: sbatch must request the identical value.
	if !contains(calls[0].args, "--cpus-per-task=24") {
		t.Fatalf("sbatch args missing --cpus-per-task=24: %v", calls[0].args)
	}
	if !contains(calls[0].args, "--mem=80G") {
		t.Fatalf("sbatch args missing --mem=80G: %v", calls[0].args)
	}
}

// TestSlurmExecutorDockerWrapperCpuLimitSkippedWhenCpusZero verifies that a
// zero/absent cpus_per_task yields --memory but not --cpus under enforcement.
func TestSlurmExecutorDockerWrapperCpuLimitSkippedWhenCpusZero(t *testing.T) {
	wrapper, _ := submitDocker(t,
		ResourceRequest{},
		ResourceRequest{MemGB: 8, EnforceContainerLimits: ptrBool(true)},
	)
	if !strings.Contains(wrapper, "--memory=8G") {
		t.Fatalf("docker wrapper missing --memory=8G:\n%s", wrapper)
	}
	if strings.Contains(wrapper, "--cpus=") {
		t.Fatalf("docker wrapper must not set --cpus when cpus_per_task is unset:\n%s", wrapper)
	}
}

// TestSlurmExecutorDockerWrapperEnforceFlagMerge verifies tri-state merge:
// station declaration wins over the instance default; absent at both levels
// defaults to false.
func TestSlurmExecutorDockerWrapperEnforceFlagMerge(t *testing.T) {
	cases := []enforceFlagCase{
		{"instance true, station unset", ptrBool(true), nil, true, true},
		{"instance true, station false", ptrBool(true), ptrBool(false), false, false},
		{"instance unset, station true", nil, ptrBool(true), true, true},
		{"instance unset, station unset", nil, nil, false, false},
		{"instance false, station true", ptrBool(false), ptrBool(true), true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wrapper, _ := submitDocker(t,
				ResourceRequest{MemGB: 40, CPUsPerTask: 16, EnforceContainerLimits: tc.instance},
				ResourceRequest{MemGB: 80, CPUsPerTask: 24, EnforceContainerLimits: tc.station},
			)
			if got := strings.Contains(wrapper, "--memory=80G"); got != tc.wantMemCap {
				t.Fatalf("memory cap = %v, want %v:\n%s", got, tc.wantMemCap, wrapper)
			}
			if got := strings.Contains(wrapper, "--cpus=24"); got != tc.wantCpusCap {
				t.Fatalf("cpu cap = %v, want %v:\n%s", got, tc.wantCpusCap, wrapper)
			}
		})
	}
}
