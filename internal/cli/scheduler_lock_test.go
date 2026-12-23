package cli

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// A check never makes a start fail: schedule start --once, 20,000 times,
// beside a loop of the probe `status` and `schedule stop` use. Before the
// fix the probe took the scheduler's own lock for a moment, and a start
// whose lock attempt fell in that moment was refused with SCHEDULER_RUNNING.
func TestScheduleStartBesideStatusIsNeverRefused(t *testing.T) {
	setupJobs(t)
	const starts = 20000
	stop := make(chan struct{})
	probed := make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				probed <- nil
				return
			default:
			}
			if _, err := schedulerRuns(); err != nil {
				probed <- err
				return
			}
		}
	}()
	refused := 0
	for range starts {
		resetOut()
		switch code := executeArgs([]string{"schedule", "start", "--once", "-o", "json"}); code {
		case 0:
		case out.ExitConflict:
			refused++
		default:
			close(stop)
			t.Fatalf("schedule start --once: exit %d", code)
		}
	}
	close(stop)
	if err := <-probed; err != nil {
		t.Fatal(err)
	}
	if refused > 0 {
		t.Fatalf("%d of %d starts refused with SCHEDULER_RUNNING while only status checked", refused, starts)
	}
}

const schedulerHomeEnv = "KONGKOW_TEST_SCHEDULER_HOME"

func schedulerHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("KONGKOW_HOME", home)
	store.Close()
	t.Cleanup(store.Close)
	return home
}

func mustRun(t *testing.T, want bool) {
	t.Helper()
	runs, err := store.SchedulerRuns()
	if err != nil {
		t.Fatal(err)
	}
	if runs != want {
		t.Fatalf("SchedulerRuns: want %v, got %v", want, runs)
	}
}

// One scheduler per data folder: a second is refused while the first
// holds it, and a check reads it as running; after the first ends, a new
// one starts and nothing reads as running before it.
func TestTwoSchedulersExcludeEachOther(t *testing.T) {
	schedulerHome(t)
	mustRun(t, false)
	release, ok, err := store.HoldScheduler()
	if err != nil || !ok {
		t.Fatalf("first scheduler: %v %v", ok, err)
	}
	mustRun(t, true)
	if _, ok, err := store.HoldScheduler(); err != nil || ok {
		t.Fatalf("second scheduler while the first runs: ok %v, err %v", ok, err)
	}
	mustRun(t, true) // the refused start took nothing from the first
	release()
	mustRun(t, false)
	release, ok, err = store.HoldScheduler()
	if err != nil || !ok {
		t.Fatalf("a scheduler after the first ended: %v %v", ok, err)
	}
	release()
}

// Two starts at the same moment: exactly one becomes the scheduler.
func TestTwoStartsAtOnceGiveOneScheduler(t *testing.T) {
	schedulerHome(t)
	for round := range 500 {
		var tried, done sync.WaitGroup
		tried.Add(2)
		done.Add(2)
		start := make(chan struct{})
		held := make(chan bool, 2)
		for range 2 {
			go func() {
				defer done.Done()
				<-start
				release, ok, err := store.HoldScheduler()
				if err != nil {
					t.Error(err)
				}
				held <- ok
				tried.Done()
				tried.Wait() // hold until the other start has tried too
				if ok {
					release()
				}
			}()
		}
		close(start)
		done.Wait()
		if n := btoi(<-held) + btoi(<-held); n != 1 {
			t.Fatalf("round %d: %d schedulers started, want 1", round, n)
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// A scheduler that was killed leaves its lock files behind; they do not
// read as running, and a new scheduler starts.
func TestAKilledSchedulerDoesNotReadAsRunning(t *testing.T) {
	home := schedulerHome(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperScheduler$", "-test.count=1")
	cmd.Env = append(os.Environ(), schedulerHomeEnv+"="+home)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	sc := bufio.NewScanner(stdout)
	if !sc.Scan() || sc.Text() != "held" {
		t.Fatalf("the scheduler process did not start: %q %v", sc.Text(), sc.Err())
	}
	mustRun(t, true)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if _, err := os.Stat(filepath.Join(home, store.SchedulerLock)); err != nil {
		t.Fatalf("the killed scheduler's lock file: %v", err)
	}
	mustRun(t, false)
	release, ok, err := store.HoldScheduler()
	if err != nil || !ok {
		t.Fatalf("a scheduler after the killed one: %v %v", ok, err)
	}
	release()
}

// TestHelperScheduler is the scheduler process of
// TestAKilledSchedulerDoesNotReadAsRunning: it holds the data folder until
// it is killed or its stdin closes.
func TestHelperScheduler(t *testing.T) {
	home := os.Getenv(schedulerHomeEnv)
	if home == "" {
		t.Skip("runs only as the helper process")
	}
	t.Setenv("KONGKOW_HOME", home)
	release, ok, err := store.HoldScheduler()
	if err != nil || !ok {
		t.Fatalf("hold: %v %v", ok, err)
	}
	defer release()
	os.Stdout.WriteString("held\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
}
