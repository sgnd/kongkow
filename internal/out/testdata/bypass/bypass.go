// Package bypass is read by TestTheRuleCatchesEveryBypass and never built.
// Every line that ends in "bypass" as a comment goes past the rule and must
// be caught; every other line keeps the rule and must not be.
package bypass

import (
	"bufio"
	"encoding/json"
	"errors"
	f "fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"syscall"
	"text/template"
	"unsafe"

	"github.com/spf13/cobra"

	"github.com/sgnd/kongkow/internal/out"
)

const target = "kongkow's own text"

type said = out.Said

type dest struct{ Target string }

type check struct{ Name out.Said }

func convTo[T ~string](s string) T { return T(s) }

func like[T ~string](_ T, s string) T { return T(s) }

func bypasses(d dest, w *out.Lines, cmd *cobra.Command, p interface{ Println(...any) }) error {
	x := d.Target
	_ = f.Sprintf("%s", x) // bypass
	_ = said(x)            // bypass
	_ = out.Said(x)        // bypass
	{
		target := d.Target
		w.Linef(target) // bypass
	}
	lf := w.Linef // bypass
	lf(x)
	e := new(out.Error)          // bypass
	e.Message = x                // bypass
	_ = &out.Error{Message: x}   // bypass
	var ew io.Writer = os.Stderr // bypass
	_, _ = ew.Write([]byte(x))
	_, _ = cmd.OutOrStderr().Write([]byte(x))                              // bypass
	_, _ = cmd.OutOrStdout().Write([]byte(x))                              // bypass
	_, _ = out.P.W.Write([]byte(x))                                        // bypass
	_, _ = bufio.NewWriter(os.Stdout).WriteString(x)                       // bypass
	_, _ = syscall.Write(2, []byte(x))                                     // bypass
	slog.Info(x)                                                           // bypass
	_ = template.Must(template.New("t").Parse(x)).Execute(io.Discard, nil) // bypass
	_, _ = os.NewFile(1, "stdout").WriteString(x)                          // bypass
	_, _ = os.Stderr.WriteString(x)                                        // bypass
	_, _ = io.WriteString(os.Stdout, x)                                    // bypass
	log.Print(x)                                                           // bypass
	println(x)                                                             // bypass
	p.Println(x)                                                           // bypass
	cmd.Println(x)                                                         // bypass
	w.Linef("target " + x)                                                 // bypass
	w.Fixed(x)                                                             // bypass
	out.P.Warnf(x)                                                         // bypass
	out.Notef(os.Stderr, x)                                                // bypass
	_ = out.Errf(out.ExitUsage, "X", "", x)                                // bypass
	_ = out.Usage(x)                                                       // bypass
	_ = errors.New(x)                                                      // bypass
	cobra.CheckErr(errors.New("own"))                                      // bypass
	tty, _ := os.OpenFile("/dev/tty", os.O_WRONLY, 0)                      // bypass
	_, _ = tty.WriteString(x)
	reflect.ValueOf(w).MethodByName("Fixed").Call(nil) // bypass
	_ = convTo[out.Said](x)                            // bypass
	_ = like(out.Said("own"), x)                       // bypass
	_ = *(*out.Said)(unsafe.Pointer(&x))               // bypass
	_ = *(*out.Said)(&x)                               // bypass
	var s out.Said
	_ = json.Unmarshal([]byte(x), &s) // bypass
	var c check
	_ = json.NewDecoder(os.Stdin).Decode(&c)                   // bypass
	_ = out.Usage("own").Map(func(string) string { return x }) // bypass
	if x == "" {
		panic(x) // bypass
	}
	return out.Errorf(x) // bypass
}

func keeps(d dest, w *out.Lines) error {
	w.Linef("target %s", d.Target)
	w.Linef(target + " and more")
	w.Fixed(target)
	w.Linef("%s %s", struct{ T string }{d.Target}, []byte(d.Target))
	out.P.Warnf("warned about %s", d.Target)
	out.Notef(os.Stderr, "notice %s", d.Target)
	if os.Stdout.Fd() == 0 {
		panic("own")
	}
	_ = out.Said("own")
	_ = errors.New("own")
	out.P.Print("x", nil, nil)
	_ = out.Usage("bad %s", d.Target).About(d.Target) // thing is JSON only, where values are exact
	_ = slices.Clone([]string{d.Target})
	_ = convTo[string](d.Target)
	_ = json.Unmarshal([]byte(d.Target), &d)
	f2, _ := os.OpenFile(d.Target, os.O_RDONLY, 0)
	_ = f2.Close()
	return out.Errorf("target %s", d.Target)
}
