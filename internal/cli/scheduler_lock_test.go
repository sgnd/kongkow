package cli

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/flock"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// longEnv set to 1 runs the long form of the tests that count races; the
// Linux job of CI sets it, other runs take the short form.
const longEnv = "KONGKOW_TEST_LONG"

// A check never makes a start fail: schedule start --once, 1,000 times
// (20,000 with KONGKOW_TEST_LONG=1), beside a loop of the probe `status`
// and `schedule stop` use. Before the fix the probe took the scheduler's
// own lock for a moment, and a start whose lock attempt fell in that
// moment was refused with SCHEDULER_RUNNING: about 1 start in 100.
func TestScheduleStartBesideStatusIsNeverRefused(t *testing.T) {
	setupJobs(t)
	starts := 1000
	if os.Getenv(longEnv) == "1" {
		starts = 20000
	}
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
	cmd, _ := helper(t, "TestHelperScheduler", home, "held")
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

// helper starts the test binary as a second process running the test
// name, and waits for its first line, want. The process ends when its
// stdin closes or it is killed.
func helper(t *testing.T, name, home, want string) (*exec.Cmd, io.Closer) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^"+name+"$", "-test.count=1")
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
	if !sc.Scan() || sc.Text() != want {
		t.Fatalf("%s did not start: %q %v", name, sc.Text(), sc.Err())
	}
	return cmd, stdin
}

// Checks cannot hold a start back: with four processes checking in a
// tight loop, every start is the scheduler within one second. When the
// checks stop, the scheduler reads as running.
func TestChecksFromManyProcessesDoNotHoldAStartBack(t *testing.T) {
	home := schedulerHome(t)
	var stdins []io.Closer
	var cmds []*exec.Cmd
	for range 4 {
		cmd, stdin := helper(t, "TestHelperChecker", home, "checking")
		cmds, stdins = append(cmds, cmd), append(stdins, stdin)
	}
	var release func()
	var slowest time.Duration
	for round := range 20 {
		began := time.Now()
		r, ok, err := store.HoldScheduler()
		took := time.Since(began)
		if err != nil || !ok {
			t.Fatalf("round %d: start: ok %v, err %v", round, ok, err)
		}
		slowest = max(slowest, took)
		if took > time.Second {
			t.Fatalf("round %d: the start took %s beside the checks", round, took)
		}
		if round < 19 {
			r()
		} else {
			release = r
		}
	}
	defer release()
	t.Logf("slowest start beside the checks: %s", slowest)
	for i, stdin := range stdins {
		stdin.Close()
		if err := cmds[i].Wait(); err != nil {
			t.Fatalf("checker %d: %v", i, err)
		}
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		runs, err := store.SchedulerRuns()
		if err != nil {
			t.Fatal(err)
		}
		if runs {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the scheduler does not read as running 5 s after the checks stopped")
		}
	}
}

// TestHelperChecker is a checking process of
// TestChecksFromManyProcessesDoNotHoldAStartBack: it checks in a tight
// loop until its stdin closes.
func TestHelperChecker(t *testing.T) {
	home := os.Getenv(schedulerHomeEnv)
	if home == "" {
		t.Skip("runs only as the helper process")
	}
	t.Setenv("KONGKOW_HOME", home)
	stop := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); close(stop) }()
	os.Stdout.WriteString("checking\n")
	for {
		select {
		case <-stop:
			return
		default:
		}
		if _, err := store.SchedulerRuns(); err != nil {
			t.Fatal(err)
		}
	}
}

// holdWithin starts a scheduler and fails the test when it is not ready
// within one second. The start goes on in the background, so a start that
// waits for ever fails the test instead of hanging it.
func holdWithin(t *testing.T) (release func()) {
	t.Helper()
	type held struct {
		release func()
		ok      bool
		err     error
	}
	done := make(chan held, 1)
	go func() {
		r, ok, err := store.HoldScheduler()
		done <- held{r, ok, err}
	}()
	select {
	case h := <-done:
		if h.err != nil || !h.ok {
			t.Fatalf("start: ok %v, err %v", h.ok, h.err)
		}
		return h.release
	case <-time.After(time.Second):
		t.Fatal("the start was not ready within 1 s while a check held the live file")
		return nil
	}
}

// A check that keeps its shared lock on the live file (a check process
// stopped between its try and its unlock) holds a start back for the
// bounded wait only. The scheduler then runs, reads as not running and
// still refuses a second start; when the check lets go it reads as
// running. A scheduler that stops before the check lets go leaves nothing
// held.
func TestACheckThatKeepsItsLockDelaysAStartOnlyBriefly(t *testing.T) {
	home := schedulerHome(t)
	cmd, stdin := helper(t, "TestHelperLiveHolder", home, "holding")
	release := holdWithin(t)
	mustRun(t, false)
	if _, ok, err := store.HoldScheduler(); err != nil || ok {
		t.Fatalf("a second start while the first runs: ok %v, err %v", ok, err)
	}
	stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("the holding check: %v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		if runs, err := store.SchedulerRuns(); err != nil {
			t.Fatal(err)
		} else if runs {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the scheduler does not read as running 5 s after the check let go")
		}
	}
	release()
	mustRun(t, false)

	// the scheduler stops before the check lets go
	cmd, stdin = helper(t, "TestHelperLiveHolder", home, "holding")
	holdWithin(t)()
	stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("the holding check: %v", err)
	}
	release = holdWithin(t)
	mustRun(t, true) // the new scheduler took the live file: the old one kept nothing
	release()
	mustRun(t, false)
}

// TestHelperLiveHolder is the check of
// TestACheckThatKeepsItsLockDelaysAStartOnlyBriefly that keeps its shared
// lock on the live file until its stdin closes.
func TestHelperLiveHolder(t *testing.T) {
	home := os.Getenv(schedulerHomeEnv)
	if home == "" {
		t.Skip("runs only as the helper process")
	}
	// the live file of internal/store, held as SchedulerRuns holds it
	f, err := os.OpenFile(filepath.Join(home, ".scheduler.live"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if ok, err := flock.TryLockShared(f); err != nil || !ok {
		t.Fatalf("shared lock: %v %v", ok, err)
	}
	os.Stdout.WriteString("holding\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
	_ = flock.Unlock(f)
}
