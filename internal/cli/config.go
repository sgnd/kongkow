package cli

import (
	"strconv"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

// setting is one of kongkow's own settings.
type setting struct {
	key     string
	def     string
	safety  bool // turning it off weakens a protection: a person only, with --yes
	meaning out.Said
	get     func(store.Settings) string
	set     func(*store.Settings, string) error
}

var settings = []setting{
	{
		key: "audit", def: "true", safety: true, meaning: "write the audit log",
		get: func(s store.Settings) string { return strconv.FormatBool(s.Audit) },
		set: func(s *store.Settings, v string) error {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return out.Usage("audit is true or false, not %s", out.Quote(v))
			}
			s.Audit = b
			return nil
		},
	},
	{
		key: "schedule.horizon-days", def: "30", meaning: "how many days ahead --next-slot looks for a free slot",
		get: func(s store.Settings) string { return strconv.Itoa(s.HorizonDays) },
		set: func(s *store.Settings, v string) error {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 366 {
				return out.Usage("schedule.horizon-days is a number of days from 1 to 366, not %s", out.Quote(v))
			}
			s.HorizonDays = n
			return nil
		},
	},
	{
		key: "output", def: "", meaning: "the format when -o is not given: json or text; empty leaves it to the terminal",
		get: func(s store.Settings) string { return s.Output },
		set: func(s *store.Settings, v string) error {
			if f, ok := outputFormat(v); ok || v == "" {
				s.Output = f
				return nil
			}
			return out.Usage("output is json, text or empty, not %s", out.Quote(v))
		},
	},
}

func settingOf(key string) (setting, error) {
	for _, s := range settings {
		if s.key == key {
			return s, nil
		}
	}
	keys := make([]string, len(settings))
	for i, s := range settings {
		keys[i] = s.key
	}
	return setting{}, out.Usage("setting %s is not one of %s", out.Quote(key), out.List(keys))
}

// meaningOf is the explanation of the setting named key, kongkow's own text.
func meaningOf(key string) out.Said {
	for _, s := range settings {
		if s.key == key {
			return s.meaning
		}
	}
	return ""
}

func configCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "config",
		Short: "Read and change Kongkow's own settings",
	}
	c.AddCommand(configGetCmd(), configSetCmd(), configShowCmd())
	return c
}

type settingRow struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	Default string `json:"default"`
	Safety  bool   `json:"safety,omitempty"`
	Meaning string `json:"meaning"`
}

func (r settingRow) Text(w *out.Lines) { w.Linef("%s = %s", r.Key, r.Value) }

func configGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get KEY",
		Short: "Print one setting",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			s, err := settingOf(args[0])
			if err != nil {
				return err
			}
			st, err := store.Load()
			if err != nil {
				return err
			}
			out.P.Print("config get", settingRow{s.key, s.get(st.Settings), s.def, s.safety, string(s.meaning)}, nil)
			return nil
		},
	}
}

func configSetCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "set KEY VALUE",
		Short: "Change one setting; a safety setting needs a person and --yes",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := settingOf(args[0])
			if err != nil {
				return err
			}
			if s.safety && isAgent() {
				return needsPerson(cmd, out.Sayf("the safety setting %s", s.key))
			}
			if s.safety && !g.yes {
				return out.Errf(out.ExitPolicy, "SAFETY_SETTING", "add --yes after the person agrees",
					"%s is a safety setting; changing it needs a person's yes", s.key)
			}
			var value string
			err = store.Update(func(st *store.State) error {
				if err := s.set(&st.Settings, args[1]); err != nil {
					return err
				}
				value = s.get(st.Settings)
				return nil
			})
			if err != nil {
				return err
			}
			entry := audit
			if s.key == "audit" {
				entry = auditAlways
			}
			entry("config set", true, map[string]any{"key": s.key, "value": value})
			out.P.Print("config set", settingRow{s.key, value, s.def, s.safety, string(s.meaning)}, nil)
			return nil
		},
	}
	return depends(c)
}

type configShowResult struct {
	Settings []settingRow `json:"settings"`
	Home     string       `json:"home"`
	Store    string       `json:"store"`
}

func (r configShowResult) Text(w *out.Lines) {
	for _, s := range r.Settings {
		def := s.Default
		if def == "" {
			def = "unset"
		}
		// the meaning is kongkow's own text: shown whole, not quoted and cut
		w.Linef("%s = %s  (default %s): %s", s.Key, s.Value, def, meaningOf(s.Key))
	}
	// whole: the notice of the move names its backup from the home folder
	w.Record(map[string]string{"home": r.Home, "store": r.Store})
}

func configShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show",
		Short: "Every setting, its default, and where Kongkow keeps its files",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			st, err := store.Load()
			if err != nil {
				return err
			}
			r := configShowResult{Home: store.Home(), Store: store.DBPath()}
			for _, s := range settings {
				r.Settings = append(r.Settings, settingRow{s.key, s.get(st.Settings), s.def, s.safety, string(s.meaning)})
			}
			out.P.Print("config show", r, nil)
			return nil
		},
	}
}
