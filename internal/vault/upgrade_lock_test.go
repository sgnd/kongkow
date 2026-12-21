package vault

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sgnd/kongkow/internal/sealdb"
	"github.com/sgnd/kongkow/internal/store"
)

const writerHomeEnv = "KONGKOW_TEST_WRITER_HOME"

// A second kongkow process that writes all through the upgrade loses no
// write: the upgrade holds the store's write lock from its start to its
// commit, the copy included, and the other process waits for it.
func TestUpgradeLosesNoWriteOfAnotherProcess(t *testing.T) {
	home := fixtureHome(t)
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperWriter$", "-test.count=1")
	cmd.Env = append(os.Environ(), writerHomeEnv+"="+home)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := filepath.Join(home, "stop")
	t.Cleanup(func() {
		_ = os.WriteFile(stop, nil, 0o600)
		_ = cmd.Wait()
	})
	wrote := make(chan string)
	go func() {
		defer close(wrote)
		sc := bufio.NewScanner(pipe)
		for sc.Scan() {
			if name, ok := strings.CutPrefix(sc.Text(), "wrote "); ok {
				wrote <- name
			}
		}
	}()
	var names []string
	waitWrites := func(n int) {
		t.Helper()
		timeout := time.After(30 * time.Second)
		for want := len(names) + n; len(names) < want; {
			select {
			case name, ok := <-wrote:
				if !ok {
					t.Fatalf("the writer stopped after %d writes", len(names))
				}
				names = append(names, name)
			case <-timeout:
				t.Fatalf("the writer wrote %d times in 30 s", len(names))
			}
		}
	}

	waitWrites(5)
	// a long upgrade, so the writer tries many times while it runs
	migrateFault = func(string, *sealdb.Tx) error {
		time.Sleep(300 * time.Millisecond)
		return nil
	}
	t.Cleanup(func() { migrateFault = nil })
	if _, err := List(); err != nil {
		t.Fatal(err)
	}
	migrateFault = nil
	waitWrites(5)
	if err := os.WriteFile(stop, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name := range wrote {
		names = append(names, name)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("the writer failed: %v", err)
	}

	store.Close()
	st, err := store.Load()
	if err != nil {
		t.Fatalf("after the upgrade: %v", err)
	}
	for _, name := range names {
		if st.Posts[name] == nil {
			t.Errorf("post %s, written by the other process, is lost", name)
		}
	}
	d, err := store.DB(false)
	if err != nil {
		t.Fatal(err)
	}
	err = d.View(context.Background(), func(tx *sealdb.Tx) error {
		last, err := tx.AuditLast()
		if err != nil {
			return err
		}
		rows, err := tx.Audit(0, int(last)+1)
		if err == nil && len(rows) != int(last) {
			err = fmt.Errorf("%d audit entries of %d", len(rows), last)
		}
		return err
	})
	if err != nil {
		t.Fatalf("the audit chain does not verify: %v", err)
	}
	if err := CheckFor("credential:tg-bot", "telegram", "api.telegram.org"); err != nil && !strings.Contains(err.Error(), "not tied to a host") {
		t.Fatalf("the upgrade did not run: %v", err)
	}
}

// TestHelperWriter is the other kongkow process of
// TestUpgradeLosesNoWriteOfAnotherProcess: it writes a post and an audit
// entry every few milliseconds, the way kongkow writes, and prints the
// name of each post once it is committed.
func TestHelperWriter(t *testing.T) {
	home := os.Getenv(writerHomeEnv)
	if home == "" {
		t.Skip("started by TestUpgradeLosesNoWriteOfAnotherProcess")
	}
	ctx := context.Background()
	path := filepath.Join(home, store.StoreFile)
	meta, err := sealdb.Peek(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	passMu.Lock()
	pass = fixturePass
	passMu.Unlock()
	m, _, err := storeMaster(meta, false)
	if err != nil {
		t.Fatal(err)
	}
	d, err := openFile(path, m)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for i := 0; ; i++ {
		if _, err := os.Stat(filepath.Join(home, "stop")); err == nil {
			return
		}
		name := fmt.Sprintf("w-%d", i)
		now := time.Now().UTC()
		b, err := json.Marshal(store.Post{Name: name, Body: "made-up", CreatedAt: now, UpdatedAt: now})
		if err != nil {
			t.Fatal(err)
		}
		err = d.Update(ctx, func(tx *sealdb.Tx) error {
			if _, err := tx.Put(store.KindPost, "", b); err != nil {
				return err
			}
			return tx.AppendAudit([]byte(`{"action":"post add","name":"` + name + `"}`))
		})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println("wrote " + name)
		time.Sleep(3 * time.Millisecond)
	}
}
