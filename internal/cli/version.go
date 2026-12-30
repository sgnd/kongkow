package cli

import (
	"runtime"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/out"
	"github.com/sgnd/kongkow/internal/store"
)

type versionInfo struct {
	Version  string `json:"version"`
	Contract int    `json:"contract"`
	Home     string `json:"home"`
	Go       string `json:"go"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
}

func (v versionInfo) Text(w *out.Lines) {
	w.Linef("kongkow %s (%s %s/%s)", v.Version, v.Go, v.OS, v.Arch)
	w.Linef("contract %d, home %s", v.Contract, v.Home)
}

func versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print Kongkow's version, its output contract and its home folder",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			printVersion()
			return nil
		},
	}
}

// printVersion is the answer of `kongkow version` and `kongkow --version`.
func printVersion() {
	out.P.Print("version", versionInfo{
		Version:  Version,
		Contract: out.Contract,
		Home:     store.Home(),
		Go:       runtime.Version(),
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
	}, nil)
}
