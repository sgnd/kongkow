package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/dest"
	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/sealdb"
	"github.com/sgnd/kongkow/internal/store"
)

// audit writes one entry of the audit log, unless the setting audit is off
// or nothing changed (a dry run). An entry it cannot write is a warning: the
// command did its work.
func audit(command string, ok bool, extra map[string]any) {
	if g.dryRun {
		return
	}
	if st, err := store.Load(); err == nil && !st.Settings.Audit {
		return
	}
	writeEntry(command, ok, extra)
}

// auditAlways writes the entry whatever the setting audit says. A change of
// that setting uses it, so turning the log off is itself the last entry.
func auditAlways(command string, ok bool, extra map[string]any) {
	if g.dryRun {
		return
	}
	writeEntry(command, ok, extra)
}

func writeEntry(command string, ok bool, extra map[string]any) {
	rec := map[string]any{
		"ts":      time.Now().UTC().Format(time.RFC3339Nano),
		"command": command,
		"ok":      ok,
		"actor":   actor(),
	}
	if isAgent() {
		rec["agent"] = true
	}
	for k, v := range extra {
		rec[k] = v
	}
	if err := writeAudit(rec); err != nil {
		out.P.Warnf("the audit log has no entry for this %s: %v", command, err)
	}
}

func writeAudit(rec map[string]any) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	d, err := store.DB(true)
	if err != nil {
		return err
	}
	return d.Update(context.Background(), func(tx *sealdb.Tx) error {
		return tx.AppendAudit(b)
	})
}

type auditEntry struct {
	Seq  int64          `json:"seq"`
	Time time.Time      `json:"time"`
	Rec  map[string]any `json:"record"`
}

type auditResult struct {
	Entries []auditEntry `json:"entries"`
}

func (r auditResult) Text(w *out.Lines) {
	if len(r.Entries) == 0 {
		w.Fixed("No audit entries yet.\n")
		return
	}
	for _, e := range r.Entries {
		cmd, _ := e.Rec["command"].(string)
		ok, _ := e.Rec["ok"].(bool)
		mark := out.Said("ok")
		if !ok {
			mark = "fail"
		}
		line := out.Sayf("%d  %s  %s  %s", e.Seq, out.Time(e.Time, "2006-01-02 15:04:05"), mark, cmd)
		on := auditTarget(e.Rec)
		if on != "" {
			line = out.Sayf("%s  %s", line, on)
		}
		if ch, _ := e.Rec["channel"].(string); ch != "" && ch != on {
			line = out.Sayf("%s  to %s", line, ch)
		}
		if msg, _ := e.Rec["error"].(string); msg != "" && !ok {
			line = out.Sayf("%s  %s", line, dest.Redact(msg))
		}
		if who, _ := e.Rec["actor"].(string); who != "" {
			line = out.Sayf("%s  by %s", line, who)
		}
		w.Fullf("%s", line)
	}
}

// auditTarget is what an entry's command acted on: its name, key or ID.
func auditTarget(rec map[string]any) string {
	for _, k := range []string{"name", "key", "id"} {
		if v, _ := rec[k].(string); v != "" {
			return v
		}
	}
	return ""
}

func auditCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "audit",
		Short: "Read and check the local audit log of what was changed and published",
	}
	c.AddCommand(auditListCmd(), auditCheckCmd(), auditExportCmd())
	return c
}

func auditListCmd() *cobra.Command {
	var limit int
	var since string
	c := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "The newest entries: who, what command, on what, the result",
		Args:    cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if limit < 0 {
				return out.Usage("--limit cannot be negative")
			}
			from, err := sinceTime(since)
			if err != nil {
				return err
			}
			warnScrub(scrubAuditLog())
			entries, err := readAudit(limit, from)
			if err != nil {
				return err
			}
			out.P.Print("audit list", auditResult{Entries: entries}, nil)
			return nil
		},
	}
	c.Flags().IntVar(&limit, "limit", 20, "how many newest entries to show (0 is all)")
	c.Flags().StringVar(&since, "since", "", "only entries from this time on (RFC 3339 or 2006-01-02 15:04)")
	return c
}

// sinceTime is --since as a time, zero when it is not given.
func sinceTime(since string) (time.Time, error) {
	if since == "" {
		return time.Time{}, nil
	}
	return parseTime(since)
}

type auditCheckResult struct {
	Entries int  `json:"entries"`
	OK      bool `json:"ok"`
}

func (r auditCheckResult) Text(w *out.Lines) {
	var word out.Said = "entries" // not countOf: it adds "s" to "entry"
	if r.Entries == 1 {
		word = "entry"
	}
	w.Linef("the audit chain of %d %s is whole", r.Entries, word)
}

func auditCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check",
		Short: "Check that the audit chain was not changed; exit 1 with the first bad entry when it was",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			n, err := checkAudit()
			if err != nil {
				return err
			}
			out.P.Print("audit check", auditCheckResult{Entries: n, OK: true}, nil)
			return nil
		},
	}
}

// checkAudit reads every entry of the audit log, which checks each one
// against the one before it and the last against the head the store keeps.
func checkAudit() (int, error) {
	d, err := store.DB(false)
	if errors.Is(err, store.ErrNoStore) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	err = d.View(context.Background(), func(tx *sealdb.Tx) error {
		last, err := tx.AuditLast()
		if err != nil {
			return err
		}
		rows, err := tx.Audit(0, int(last)+1)
		n = len(rows)
		return err
	})
	if errors.Is(err, sealdb.ErrTampered) {
		return n, out.Errf(out.ExitError, "STATE_CORRUPT",
			"the audit log was changed outside Kongkow; keep the data folder as it is, and compare it with a backup",
			"audit entry %d or the end of the log does not match the chain: %v", n+1, err)
	}
	return n, err
}

func auditExportCmd() *cobra.Command {
	var file, since string
	c := &cobra.Command{
		Use:   "export",
		Short: "Save the audit log as JSON lines",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if file == "" {
				return out.Usage("need --file PATH")
			}
			from, err := sinceTime(since)
			if err != nil {
				return err
			}
			entries, err := readAudit(0, from)
			if err != nil {
				return err
			}
			slices.Reverse(entries) // oldest first, as a log reads
			var b []byte
			for _, e := range entries {
				line, err := json.Marshal(e)
				if err != nil {
					return err
				}
				b = append(append(b, line...), '\n')
			}
			if g.dryRun {
				out.P.Print("audit export", map[string]any{"file": file, "entries": len(entries), "action": "would_write"}, nil)
				return nil
			}
			if err := writeNewFile(file, b); err != nil {
				return err
			}
			out.P.Print("audit export", map[string]any{"file": file, "entries": len(entries), "action": "written"}, nil)
			return nil
		},
	}
	c.Flags().StringVar(&file, "file", "", "the file to write; it must not exist")
	c.Flags().StringVar(&since, "since", "", "only entries from this time on (RFC 3339 or 2006-01-02 15:04)")
	return personOnly(c)
}

// writeNewFile writes b to a new file at path, mode 0600, and never over
// a file that is there.
func writeNewFile(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return out.Errf(out.ExitConflict, "EXISTS", "give a --file that does not exist yet", "%s exists; Kongkow does not write over it", path)
	}
	if err == nil {
		_, err = f.Write(b)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		return out.Errf(out.ExitError, "WRITE_FAILED", "check that you may write there", "%v", err)
	}
	return nil
}

// readAudit is the newest limit entries (0: all) from the time from on,
// newest first, with tokens taken out of every text.
func readAudit(limit int, from time.Time) ([]auditEntry, error) {
	d, err := store.DB(false)
	if errors.Is(err, store.ErrNoStore) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rows []sealdb.AuditRow
	err = d.View(context.Background(), func(tx *sealdb.Tx) error {
		last, err := tx.AuditLast()
		if err != nil || last == 0 {
			return err
		}
		// without --since only the newest limit entries are read, so an
		// older entry that cannot be read does not stop the list
		after := int64(0)
		if limit > 0 && from.IsZero() && int64(limit) < last {
			after = last - int64(limit)
		}
		rows, err = tx.Audit(after, int(last-after)+1)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make([]auditEntry, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		if !from.IsZero() && r.Time.Before(from) {
			break
		}
		var m map[string]any
		if err := json.Unmarshal(r.Data, &m); err != nil {
			m = map[string]any{"raw": dest.Redact(string(r.Data))}
		}
		for k, v := range m {
			if s, ok := v.(string); ok {
				m[k] = dest.Redact(s)
			}
		}
		out = append(out, auditEntry{Seq: r.Seq, Time: r.Time, Rec: m})
		if limit > 0 && len(out) == limit {
			break
		}
	}
	return out, nil
}

// auditScrubbed is the store meta key set once the audit log was checked
// for tokens an earlier version wrote, so the check runs once per store.
const auditScrubbed = "audit_scrubbed_v1"

// scrubAuditLog takes bot tokens out of the audit entries that an earlier
// version wrote (it saved the failed request's URL, token included). The
// rewrite keeps the chain whole, leaves one "audit redact" entry that says
// it happened, and lands in one write step. It runs once per store. A store
// that cannot be read is not reported here: the command itself says so.
func scrubAuditLog() error {
	if g.dryRun {
		return nil
	}
	d, err := store.DB(false)
	if err != nil {
		return nil
	}
	done := false
	err = d.View(context.Background(), func(tx *sealdb.Tx) error {
		v, err := tx.Meta(auditScrubbed)
		done = v == "1"
		return err
	})
	if err != nil || done {
		return err
	}
	if d, err = store.DB(true); err != nil {
		return err
	}
	return d.Update(context.Background(), func(tx *sealdb.Tx) error {
		n, from, err := tx.RedactAudit()
		if err != nil {
			return err
		}
		if n > 0 {
			b, err := json.Marshal(map[string]any{
				"ts": time.Now().UTC().Format(time.RFC3339), "command": "audit redact",
				"ok": true, "entries": n, "from_seq": from,
			})
			if err != nil {
				return err
			}
			if err := tx.AppendAudit(b); err != nil {
				return err
			}
		}
		return tx.SetMeta(auditScrubbed, "1")
	})
}

// warnScrub says in one line that old entries still hold what an earlier
// version saved. The command goes on: they are hidden wherever they are shown.
func warnScrub(err error) {
	if err != nil {
		out.P.Warnf("old entries could not be cleaned of saved tokens (%s); they stay hidden when shown, and the next run tries again",
			dest.Redact(strings.ReplaceAll(err.Error(), "\n", "; ")))
	}
}
